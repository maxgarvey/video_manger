' components/MainScene.brs
'
' Controller for the root Scene.  Owns the navigation stack and routes navAction
' signals from child components.

' Registry section name and key used to persist the server URL across launches.
Sub init()
    Print "MainScene: init"
    m.REGISTRY_SECTION = "VideoManger"
    m.REGISTRY_KEY_URL = "serverURL"

    ' m.stack holds the array of currently-visible component nodes (bottom =
    ' index 0, top = last element).  Only the top node is shown; the rest are
    ' detached but kept so state is preserved on back-navigation.
    m.stack = []
    m.serverURL = ""
    m.serverMACs = ""
    m.serverID   = ""
    m.castPollTask = Invalid
    m.finder = Invalid
    m.reconnectQuiet = False
    m.reconnectTimer = m.top.FindNode("reconnectTimer")
    m.reconnectTimer.ObserveField("fire", "onReconnectTimer")

    ' Attempt to load a previously-saved server URL from persistent storage.
    section = CreateObject("roRegistrySection", m.REGISTRY_SECTION)
    If section.Exists(m.REGISTRY_KEY_URL)
        m.serverURL = section.Read(m.REGISTRY_KEY_URL)
    End If
    If section.Exists("serverMACs") Then m.serverMACs = section.Read("serverMACs")
    If section.Exists("serverID") Then m.serverID = section.Read("serverID")

    ' Hook the cast-poll timer (declared in MainScene.xml).
    m.castPollTimer = m.top.FindNode("castPollTimer")
    If m.castPollTimer <> Invalid
        m.castPollTimer.ObserveField("fire", "onCastPollTick")
    End If

    ' Stop/start polling based on whether the channel has focus (foreground).
    m.top.ObserveField("focusedChild", "onFocusedChildChange")

    ' Connect finds the PC (using the saved address first) and then fires
    ' serverSaved, which opens the menu.
    pushView("Connect", {})
End Sub

' ── Cast-to-Roku polling ──────────────────────────────────────────────────────

Sub startCastPolling()
    If m.serverURL = "" Or m.serverURL = Invalid Then Return
    If m.castPollTimer = Invalid Then Return
    m.castPollTimer.control = "start"
    Print "MainScene: cast polling started"
End Sub

Sub stopCastPolling()
    If m.castPollTimer = Invalid Then Return
    m.castPollTimer.control = "stop"
    ' A poll in flight is left to finish: the PC hands out each cast only once.
    Print "MainScene: cast polling stopped"
End Sub

' Stop polling when the channel is backgrounded (focusedChild goes Invalid),
' resume when it comes back to the foreground.
Sub onFocusedChildChange()
    If m.top.focusedChild = Invalid
        stopCastPolling()
    Else
        startCastPolling()
    End If
End Sub

Sub onCastPollTick()
    ' Skip if a poll is already in flight.
    If m.castPollTask <> Invalid Then Return
    If m.serverURL = "" Or m.serverURL = Invalid Then Return

    m.castPollTask = CreateObject("roSGNode", "HttpTask")
    If m.castPollTask = Invalid Then Return
    m.castPollTask.url = m.serverURL + "/roku/poll" + versionQuery()
    m.castPollTask.ObserveField("result", "onCastPollResult")
    m.castPollTask.ObserveField("errMsg",  "onCastPollDone")
    m.castPollTask.ObserveField("status",  "onCastPollDone")
    m.castPollTask.control = "RUN"
End Sub

Sub onCastPollResult()
    ' A non-empty result means a video was queued — play it immediately.
    If m.castPollTask = Invalid Then Return
    raw = m.castPollTask.result
    m.castPollTask = Invalid
    If raw = "" Or raw = Invalid Then Return
    video = ParseJSON(raw)
    If video = Invalid Then Return
    Print "MainScene: cast received video id="; video.id; " title="; video.title
    If m.stack.Count() > 0 And m.stack[m.stack.Count() - 1].subtype() = "Player"
        replacePlayer(video, 0)
        Return
    End If
    pushView("Player", {
        videoData: video
        serverURL: m.serverURL
    })
End Sub

' Plays another video instead of the one on screen. Back then leads to where the
' first one was started.
Sub replacePlayer(video As Object, unattended As Integer)
    old = m.stack.Pop()
    old.closing = True    ' saves its position
    m.top.RemoveChild(old)
    pushView("Player", {
        videoData: video
        serverURL: m.serverURL
        unattended: unattended
    })
End Sub

' Connects to the server that opened the channel, which then hands over the
' video when polled. It is saved like any other once it has answered.
Sub onCastServer()
    url = m.top.castServer
    If Left(url, 7) <> "http://" Then Return
    ' Even at the saved address, it may be a different library now.
    m.serverURL  = url
    m.serverMACs = ""
    m.serverID   = ""
    While m.stack.Count() > 0
        old = m.stack.Pop()
        If old.HasField("isActive") Then old.isActive = False    ' stops its search
        m.top.RemoveChild(old)
    End While
    pushView("Connect", {})
End Sub

Sub onCastPollDone()
    ' 204 or error — nothing to play, just reset so the next tick can fire.
    m.castPollTask = Invalid
End Sub

' ---------------------------------------------------------------------------
' pushView(compName, params)
'
' Creates a new instance of the named component, applies params as field
' values, appends it to the navigation stack, and adds it as a child of the
' scene so it becomes visible.
' ---------------------------------------------------------------------------
Sub pushView(compName, params)
    stopReconnect()
    node = CreateObject("roSGNode", compName)
    If node = Invalid
        Print "MainScene: could not create component "; compName
        Return
    End If

    ' Always inject the current server URL so child components don't need to
    ' read the registry themselves.
    If node.HasField("serverURL")
        node.serverURL = m.serverURL
    End If
    If node.HasField("serverMACs") Then node.serverMACs = m.serverMACs
    If node.HasField("serverID") Then node.serverID = m.serverID

    ' Apply caller-supplied field values (e.g. mode, showName, …).
    If params <> Invalid
        ' "mode" goes last because setting it starts loading, which needs the rest.
        For Each key In params
            If LCase(key) <> "mode" And node.HasField(key)
                node[key] = params[key]
            End If
        End For
        If params.mode <> Invalid And node.HasField("mode") Then node.mode = params.mode
    End If

    ' Watch the navAction field so the component can signal navigation events.
    node.ObserveField("navAction", "onNavAction")

    ' Hide the previous top-of-stack view to avoid rendering both at once.
    If m.stack.Count() > 0
        covered = m.stack[m.stack.Count() - 1]
        covered.visible = False
        If covered.HasField("isActive") Then covered.isActive = False
    End If

    m.stack.Push(node)
    m.top.AppendChild(node)

    ' Give focus to the new view.  Components that manage an internal focused
    ' child (e.g. ServerSetup → Keyboard, ContentList → LabelList) expose an
    ' `isActive` field; setting it here (after AppendChild) lets them call
    ' SetFocus on the right child now that they are in the scene tree.
    ' Components without `isActive` fall back to focusing the node itself.
    If node.HasField("isActive")
        node.isActive = True
    Else
        node.SetFocus(True)
    End If
End Sub

' ---------------------------------------------------------------------------
' popView()
'
' Removes the top component from the stack and restores the previous one.
' If the stack would become empty after a pop, the channel exits.
' ---------------------------------------------------------------------------
Sub popView()
    If m.stack.Count() = 0
        Return
    End If
    stopReconnect()

    ' Detach the current top view.
    topNode = m.stack.Pop()
    m.top.RemoveChild(topNode)

    If m.stack.Count() = 0
        ' No more views – exit the channel back to the Roku home screen.
        m.top.exitChannel = True
        Return
    End If

    ' Re-show the previous view and give it focus.
    prevNode = m.stack[m.stack.Count() - 1]
    prevNode.visible = True
    If prevNode.HasField("isActive")
        ' Toggle to ensure onChange fires even if already True.
        prevNode.isActive = False
        prevNode.isActive = True
    Else
        prevNode.SetFocus(True)
    End If
End Sub

' ---------------------------------------------------------------------------
' onNavAction()
'
' Called whenever any child component sets its navAction field.
' Dispatches to the correct navigation handler based on action type.
' ---------------------------------------------------------------------------
Sub onNavAction()
    ' The observer receives the new field value via m.top.findNode mechanism,
    ' but since multiple nodes can fire, we must read from the sender.
    ' Roku fires the callback with the field value as the argument when using
    ' the two-argument observeField form; here we use the single-arg form so
    ' we walk the stack to find who fired.
    action = Invalid
    For i = m.stack.Count() - 1 To 0 Step -1
        candidate = m.stack[i].navAction
        If candidate <> Invalid And Type(candidate) = "roAssociativeArray"
            action = candidate
            Exit For
        End If
    End For

    If action = Invalid Or action.Lookup("type") = Invalid
        Return
    End If

    actionType = action.type

    If actionType = "back"
        popView()

    Else If actionType = "push"
        compName = action.comp
        params = action.params
        If params = Invalid
            params = {}
        End If
        pushView(compName, params)

    Else If actionType = "play"
        videoData = action.videoData
        If videoData = Invalid
            Print "MainScene: play action missing videoData"
            Return
        End If
        pushView("Player", {
            videoData: videoData
            serverURL: m.serverURL
        })

    Else If actionType = "playNext"
        replacePlayer(action.videoData, action.unattended)

    Else If actionType = "lost"
        startReconnect(False)

    Else If actionType = "serverSaved"
        If action.serverURL = Invalid Or action.serverURL = ""
            Print "MainScene: serverSaved action has empty URL"
            Return
        End If
        stopReconnect()
        saveServer(action.serverURL, action.serverMACs, action.serverID)

        ' Replace the entire stack with the main menu.
        While m.stack.Count() > 0
            old = m.stack.Pop()
            m.top.RemoveChild(old)
        End While

        pushView("ContentList", {
            mode: "menu"
            serverURL: m.serverURL
        })
        startCastPolling()
    End If
End Sub

' Remembers the server across launches. The hardware addresses let us wake the
' PC, and the id tells its library from others that may answer there.
Sub saveServer(url As String, macs As String, id As String)
    m.serverURL  = url
    m.serverMACs = macs
    m.serverID   = id
    section = CreateObject("roRegistrySection", m.REGISTRY_SECTION)
    section.Write(m.REGISTRY_KEY_URL, url)
    section.Write("serverMACs", macs)
    section.Write("serverID", id)
    section.Flush()
End Sub

' ── Reconnecting ──────────────────────────────────────────────────────────────
'
' The views stay as they are meanwhile, so the viewer keeps their place.

' quiet – search without waking the PC or reporting progress
Sub startReconnect(quiet As Boolean)
    stopReconnect()
    m.reconnectQuiet = quiet
    m.finder = CreateObject("roSGNode", "DiscoveryTask")
    m.finder.savedURL = m.serverURL
    m.finder.savedID  = m.serverID
    If Not quiet Then m.finder.savedMACs = m.serverMACs
    m.finder.ObserveField("status", "onFinderStatus")
    m.finder.ObserveField("url",    "onFinderFound")
    m.finder.ObserveField("failed", "onFinderFailed")
    m.finder.control = "RUN"
End Sub

Sub stopReconnect()
    m.reconnectTimer.control = "stop"
    If m.finder = Invalid Then Return
    m.finder.UnobserveField("status")
    m.finder.UnobserveField("url")
    m.finder.UnobserveField("failed")
    m.finder.control = "STOP"
    m.finder = Invalid
End Sub

Sub onFinderStatus()
    If m.finder <> Invalid And Not m.reconnectQuiet Then notify(m.finder.status)
End Sub

Sub onFinderFound()
    If m.finder = Invalid Then Return
    url  = m.finder.url
    macs = m.finder.macs
    id   = m.finder.serverID
    stopReconnect()
    saveServer(url, macs, id)
    For Each view In m.stack
        If view.HasField("serverURL") And view.serverURL <> url Then view.serverURL = url
    End For
    If m.stack.Count() = 0 Then Return
    top = m.stack[m.stack.Count() - 1]
    If top.HasField("reload") Then top.reload = True
End Sub

Sub onFinderFailed()
    stopReconnect()
    notify("Can't find your PC. Check that it's on and that Video Manger is running. Still looking…")
    m.reconnectTimer.control = "start"
End Sub

Sub onReconnectTimer()
    startReconnect(True)
End Sub

Sub notify(text As String)
    If m.stack.Count() = 0 Then Return
    top = m.stack[m.stack.Count() - 1]
    If top.HasField("notice") Then top.notice = text
End Sub
