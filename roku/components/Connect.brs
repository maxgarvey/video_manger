' components/Connect.brs
'
' At launch, goes straight to the saved server or the only one there is. With
' several to choose from, or when opened by "Switch Server" (pick), lists them.

Sub init()
    m.status  = m.top.FindNode("status")
    m.hint    = m.top.FindNode("hint")
    m.list    = m.top.FindNode("servers")
    m.timer   = m.top.FindNode("retryTimer")
    m.task    = Invalid
    m.quiet   = False    ' searching again behind the "couldn't find" message
    m.failed  = False
    m.servers = []
    m.timer.ObserveField("fire", "onRetryTimer")
    m.list.ObserveField("itemSelected", "onServerSelected")
End Sub

Sub onActivated()
    If Not m.top.isActive
        stopSearch()
        Return
    End If
    startSearch(False)
End Sub

Sub startSearch(quiet As Boolean)
    stopSearch()
    m.quiet = quiet
    If Not quiet
        m.failed = False
        m.top.SetFocus(True)
        m.list.visible = False
        m.status.text = "Connecting to your PC…"
        setHint("")
    End If
    m.task = CreateObject("roSGNode", "DiscoveryTask")
    m.task.savedURL = m.top.serverURL
    m.task.savedID  = m.top.serverID
    ' Only wake the PC when asked to, not for as long as this screen is open.
    If Not quiet Then m.task.savedMACs = m.top.serverMACs
    m.task.offerOthers = True
    If m.top.pick Then m.task.mode = "list"
    m.task.ObserveField("status",  "onStatus")
    m.task.ObserveField("url",     "onFound")
    m.task.ObserveField("servers", "onServers")
    m.task.ObserveField("failed",  "onFailed")
    m.task.control = "RUN"
End Sub

Sub stopSearch()
    m.timer.control = "stop"
    If m.task = Invalid Then Return
    m.task.UnobserveField("status")
    m.task.UnobserveField("url")
    m.task.UnobserveField("servers")
    m.task.UnobserveField("failed")
    m.task.control = "STOP"
    m.task = Invalid
End Sub

Sub setHint(okAction As String)
    leave = "exit"
    If m.top.pick Then leave = "go back"
    text = "*  type the address      BACK  " + leave
    If okAction <> "" Then text = "OK  " + okAction + "      " + text
    m.hint.text = text
End Sub

Sub onStatus()
    If m.task <> Invalid And Not m.quiet Then m.status.text = m.task.status
End Sub

Sub onFound()
    If m.task = Invalid Then Return
    action = {type: "serverSaved", serverURL: m.task.url, serverMACs: m.task.macs, serverID: m.task.serverID}
    stopSearch()
    m.top.navAction = action
End Sub

Sub onServers()
    If m.task = Invalid Then Return
    m.servers = m.task.servers
    stopSearch()
    m.failed = False

    root = CreateObject("roSGNode", "ContentNode")
    current = 0
    For i = 0 To m.servers.Count() - 1
        server = m.servers[i]
        place = hostAndPort(server.url)
        If server.host <> "" Then place = server.host + "  ·  " + place
        item = root.CreateChild("ContentNode")
        item.title = server.name + "   (" + place + ")"
        If server.url = m.top.serverURL Then current = i
    End For
    root.CreateChild("ContentNode").title = "Search Again"
    m.list.content = root
    m.list.jumpToItem = current
    m.list.visible = True
    m.list.SetFocus(True)
    m.status.text = "Choose a server"
    setHint("connect")
End Sub

Function hostAndPort(url As String) As String
    parts = url.Tokenize("/")
    Return parts[parts.Count() - 1]
End Function

Sub onServerSelected()
    i = m.list.itemSelected
    If i < 0 Then Return
    If i >= m.servers.Count()
        startSearch(False)
        Return
    End If
    server = m.servers[i]
    m.top.navAction = {type: "serverSaved", serverURL: server.url, serverMACs: server.macs, serverID: server.id}
End Sub

' Keeps looking, so that starting the PC is all the viewer has to do.
Sub onFailed()
    stopSearch()
    m.failed = True
    m.status.text = "Couldn't find your PC. Check that it's on, connected to the same network, and that Video Manger is running. This screen keeps looking."
    setHint("try again now")
    m.timer.control = "start"
End Sub

Sub onRetryTimer()
    startSearch(True)
End Sub

Function onKeyEvent(key As String, press As Boolean) As Boolean
    If Not press Then Return False
    If key = "OK"
        If m.failed Then startSearch(False)
        Return True
    Else If key = "options"
        stopSearch()
        m.top.navAction = {type: "push", comp: "ServerSetup", params: {}}
        Return True
    Else If key = "back"
        stopSearch()
        m.top.navAction = {type: "back"}
        Return True
    End If
    Return False
End Function
