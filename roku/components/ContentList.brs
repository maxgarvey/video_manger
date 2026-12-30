' components/ContentList.brs
'
' All HTTP calls run via HttpTask (a Task node) on a background thread so the
' UI render thread is never blocked.

Sub init()
    m.items        = []
    m.pendingMode  = ""
    m.fetchTask    = Invalid
    m.randomTask   = Invalid
    m.updateTask   = Invalid
    m.updateReady  = False
    m.updating     = False
    m.updateChecks = 0
    m.useThumbGrid = False

    m.list        = m.top.FindNode("list")
    m.thumbGrid   = m.top.FindNode("thumbGrid")
    m.titleLabel  = m.top.FindNode("titleLabel")
    m.statusLabel = m.top.FindNode("statusLabel")

    m.updateTimer = m.top.FindNode("updateTimer")
    m.updateTimer.ObserveField("fire", "checkForUpdate")

    m.list.ObserveField("itemSelected",      "onItemSelected")
    m.thumbGrid.ObserveField("itemSelected", "onThumbGridSelected")
End Sub

' Called by MainScene after AppendChild — safe to call SetFocus here.
Sub onActivated()
    If m.useThumbGrid
        m.thumbGrid.SetFocus(True)
    Else
        m.list.SetFocus(True)
    End If
End Sub

' ── Field change handlers ─────────────────────────────────────────────────────

Sub onServerURLChange()
    If m.top.mode <> "" And m.top.serverURL <> ""
        loadContent()
    End If
End Sub

Sub onModeChange()
    If m.top.serverURL <> ""
        loadContent()
    End If
End Sub

' ── Content loading ───────────────────────────────────────────────────────────

Sub loadContent()
    mode = m.top.mode
    m.statusLabel.text = "Loading…"
    m.items = []

    If mode = "menu"
        ' Menu is static — no HTTP needed.
        loadMenu()
        Return
    End If

    url = buildURL(mode)
    If url = ""
        m.statusLabel.text = "Unknown mode: " + mode
        Return
    End If

    startFetch(url, mode)
End Sub

Function buildURL(mode As String) As String
    s = m.top.serverURL
    If mode = "shows"
        Return s + "/api/shows"
    Else If mode = "seasons"
        Return s + "/api/shows/" + urlEncode(m.top.showName) + "/seasons"
    Else If mode = "episodes"
        Return s + "/api/shows/" + urlEncode(m.top.showName) + "/seasons/" + m.top.seasonNumber.ToStr() + "/episodes"
    Else If mode = "videos"
        Return s + "/api/browse?type=" + urlEncode(m.top.videoType) + "&dir=" + m.top.dirID + "&path=" + urlEncode(m.top.folderPath)
    Else If mode = "flat"
        ' For PCs running a version without /api/browse.
        Return s + "/api/videos?type=" + urlEncode(m.top.videoType)
    Else If mode = "recent"
        Return s + "/api/recently-watched"
    End If
    Return ""
End Function

Sub startFetch(url As String, mode As String)
    ' Stop any in-flight request for a previous mode.
    If m.fetchTask <> Invalid
        m.fetchTask.control = "STOP"
        m.fetchTask = Invalid
    End If

    m.pendingMode = mode

    Print "ContentList: startFetch url="; url; " mode="; mode
    m.fetchTask = CreateObject("roSGNode", "HttpTask")
    If m.fetchTask = Invalid
        Print "ContentList: ERROR - could not create HttpTask"
        m.statusLabel.text = "Internal error: HttpTask missing"
        Return
    End If
    m.fetchTask.url = url
    m.fetchTask.ObserveField("result", "onFetchDone")
    m.fetchTask.ObserveField("errMsg", "onFetchError")
    m.fetchTask.control = "RUN"
    Print "ContentList: HttpTask started"
End Sub

Sub onFetchDone()
    Print "ContentList: onFetchDone fired"
    data = ParseJSON(m.fetchTask.result)
    mode = m.pendingMode

    If mode = "shows"
        processShows(data)
    Else If mode = "seasons"
        processSeasons(data)
    Else If mode = "episodes"
        processEpisodes(data)
    Else If mode = "videos"
        processVideos(data.videos, data.folders)
    Else If mode = "flat"
        processVideos(data, [])
    Else If mode = "recent"
        processRecent(data)
    End If
End Sub

Sub onFetchError()
    msg = m.fetchTask.errMsg
    Print "ContentList: onFetchError msg="; msg
    If m.pendingMode = "videos" And m.top.dirID = ""
        startFetch(buildURL("flat"), "flat")
        Return
    End If
    m.statusLabel.text = "Can't reach your PC. Press Back, then choose Reconnect to PC."
End Sub

' ── Menu mode ─────────────────────────────────────────────────────────────────

Sub loadMenu()
    m.titleLabel.text = "Video Manger"
    m.statusLabel.text = ""

    labels = ["Recently Watched", "TV Shows", "Movies", "All Videos", "Search", "Random", "Reconnect to PC", "Enter PC Address"]
    m.items = [
        {menuAction: "recent"},
        {menuAction: "shows"},
        {menuAction: "videos", videoType: "Movie"},
        {menuAction: "videos", videoType: ""},
        {menuAction: "search"},
        {menuAction: "random"},
        {menuAction: "reconnect"},
        {menuAction: "changeServer"}
    ]

    populateList(labels)
    checkForUpdate()
End Sub

' ── Updating this channel ─────────────────────────────────────────────────────
'
' The PC installs updates (see roku_update.go); this only asks it to. A PC
' running a version without that answers with an error, which is ignored.

Sub checkForUpdate()
    ' Skip if a check is still in flight.
    If m.updateTask <> Invalid Then Return
    If m.updating
        m.updateChecks = m.updateChecks + 1
        If m.updateChecks > 60
            stopUpdating("The update is taking too long. Try again, or check Settings on your PC.")
            Return
        End If
    End If
    m.updateTask = CreateObject("roSGNode", "HttpTask")
    m.updateTask.url = m.top.serverURL + "/roku/update" + versionQuery()
    m.updateTask.ObserveField("result", "onUpdateStatus")
    m.updateTask.ObserveField("errMsg", "onUpdateStatusError")
    m.updateTask.control = "RUN"
End Sub

Sub onUpdateStatus()
    status = ParseJSON(m.updateTask.result)
    m.updateTask = Invalid
    If Type(status) <> "roAssociativeArray" Or status.available = Invalid Then Return

    If m.updating
        ' A finished update closes the channel, so only failures end up here.
        If Not status.updating And status.error <> "" Then stopUpdating(status.error)
        Return
    End If

    m.updateReady = status.ready
    If status.available And m.items.Count() > 0 And m.items[m.items.Count() - 1].menuAction <> "update"
        ' Added to the existing list so the highlighted item stays put.
        item = m.list.content.CreateChild("ContentNode")
        item.title = "Update Available"
        m.items.Push({menuAction: "update"})
    End If
End Sub

Sub onUpdateStatusError()
    m.updateTask = Invalid
End Sub

Sub startUpdate()
    If m.updating Then Return
    If Not m.updateReady
        m.statusLabel.text = "To turn on updates, open Settings in Video Manger on your PC and enter this Roku's password."
        checkForUpdate()    ' it may have been entered since
        Return
    End If
    m.updating = True
    m.updateChecks = 0
    m.statusLabel.text = "Updating… Video Manger will close and open again."
    m.updateStart = CreateObject("roSGNode", "HttpTask")
    m.updateStart.url = m.top.serverURL + "/roku/update"
    m.updateStart.method = "POST"
    m.updateStart.ObserveField("errMsg", "onUpdateStartError")
    m.updateStart.ObserveField("status", "onUpdateStarted")
    m.updateStart.control = "RUN"
End Sub

Sub onUpdateStarted()
    If m.updating And m.updateStart.status = 202 Then m.updateTimer.control = "start"
End Sub

Sub onUpdateStartError()
    stopUpdating("The update couldn't be started. Check Settings on your PC.")
End Sub

Sub stopUpdating(message As String)
    m.updating = False
    m.updateTimer.control = "stop"
    m.statusLabel.text = message
End Sub

' ── Data processors (called from onFetchDone on the render thread) ────────────

Sub processShows(data As Dynamic)
    m.titleLabel.text = "TV Shows"
    If data = Invalid Or data.Count() = 0
        m.statusLabel.text = "No shows found."
        populateList([])
        Return
    End If

    labels = []
    m.items = []
    For Each show In data
        label = show.title
        If show.season_count > 0
            label = label + " (" + show.season_count.ToStr() + " season"
            If show.season_count <> 1
                label = label + "s"
            End If
            label = label + ")"
        End If
        labels.Push(label)
        m.items.Push(show)
    End For

    m.statusLabel.text = ""
    populateList(labels)
End Sub

Sub processSeasons(data As Dynamic)
    m.titleLabel.text = m.top.showName + " – Seasons"
    If data = Invalid Or data.Count() = 0
        m.statusLabel.text = "No seasons found."
        populateList([])
        Return
    End If

    labels = []
    m.items = []
    For Each season In data
        label = "Season " + season.number.ToStr()
        label = label + " (" + season.episode_count.ToStr() + " episode"
        If season.episode_count <> 1
            label = label + "s"
        End If
        label = label + ")"
        labels.Push(label)
        m.items.Push(season)
    End For

    m.statusLabel.text = ""
    populateList(labels)
End Sub

Sub processEpisodes(data As Dynamic)
    m.titleLabel.text = m.top.showName + " – Season " + m.top.seasonNumber.ToStr()
    If data = Invalid Or data.Count() = 0
        m.statusLabel.text = "No episodes found."
        populateList([])
        Return
    End If

    rows    = []
    m.items = []
    For Each ep In data
        label = "E" + Right("0" + ep.episode.ToStr(), 2)
        If ep.episode_title <> "" And ep.episode_title <> Invalid
            label = label + " – " + ep.episode_title
        Else If ep.title <> "" And ep.title <> Invalid
            label = label + " – " + ep.title
        End If
        If ep.duration_s <> Invalid And ep.duration_s > 0
            label = label + " (" + formatDuration(ep.duration_s) + ")"
        End If
        m.items.Push(ep)
        rows.Push({title: label, detail: ep.location, thumb: thumbURL(ep)})
    End For

    m.statusLabel.text = ""
    populateThumbGrid(rows)
End Sub

Sub processVideos(videos As Dynamic, folders As Dynamic)
    videoType = m.top.videoType
    If m.top.folderLabel <> ""
        m.titleLabel.text = m.top.folderLabel
    Else If videoType <> ""
        m.titleLabel.text = videoType + "s"
    Else
        m.titleLabel.text = "All Videos"
    End If

    If videos = Invalid Then videos = []
    If folders = Invalid Then folders = []
    If videos.Count() + folders.Count() = 0
        m.statusLabel.text = "No videos found."
        populateList([])
        Return
    End If

    rows    = []
    m.items = []
    For Each f In folders
        f.isFolder = True
        m.items.Push(f)
        rows.Push({title: f.name, detail: f.video_count.ToStr() + " videos  ·  " + f.location, thumb: thumbURL(f), isFolder: True})
    End For
    For Each v In videos
        label = v.title
        If v.duration_s <> Invalid And v.duration_s > 0
            label = label + " (" + formatDuration(v.duration_s) + ")"
        End If
        m.items.Push(v)
        rows.Push({title: label, detail: v.location, thumb: thumbURL(v)})
    End For

    m.statusLabel.text = ""
    populateThumbGrid(rows)
End Sub

Function thumbURL(item As Object) As String
    If item.thumbnail_url = Invalid Or item.thumbnail_url = "" Then Return ""
    Return m.top.serverURL + item.thumbnail_url
End Function

Sub processRecent(data As Dynamic)
    m.titleLabel.text = "Recently Watched"
    If data = Invalid Or data.Count() = 0
        m.statusLabel.text = "Nothing watched yet."
        populateList([])
        Return
    End If

    rows    = []
    m.items = []
    For Each entry In data
        label = entry.title
        If entry.position_s <> Invalid And entry.position_s > 30
            label = label + " [at " + formatDuration(entry.position_s) + "]"
        End If
        m.items.Push(entry)
        rows.Push({title: label, detail: entry.location, thumb: thumbURL(entry)})
    End For

    m.statusLabel.text = ""
    populateThumbGrid(rows)
End Sub

' ── List helpers ──────────────────────────────────────────────────────────────

Sub populateList(labels As Object)
    root = CreateObject("roSGNode", "ContentNode")
    For Each label In labels
        item = root.CreateChild("ContentNode")
        item.title = label
    End For
    m.list.content = root
    m.list.visible = True
    m.thumbGrid.visible = False
    m.useThumbGrid = False
    m.list.SetFocus(True)
End Sub

' Populate the thumbnail grid for video-item modes (episodes, videos, recent).
' rows – array of {title, detail, thumb, isFolder}; see videoRows() in api.brs
Sub populateThumbGrid(rows As Object)
    m.thumbGrid.content = videoRows(rows)
    m.thumbGrid.visible = True
    m.list.visible = False
    m.useThumbGrid = True
    m.thumbGrid.SetFocus(True)
End Sub

' ── Selection handler ─────────────────────────────────────────────────────────

Sub onItemSelected()
    idx = m.list.itemSelected
    If idx < 0 Or idx >= m.items.Count()
        Return
    End If

    item = m.items[idx]
    mode = m.top.mode

    If mode = "menu"
        handleMenuSelect(item)
    Else If mode = "shows"
        m.top.navAction = {
            type: "push",
            comp: "ContentList",
            params: {
                mode: "seasons",
                showName: item.title,
                serverURL: m.top.serverURL
            }
        }
    Else If mode = "seasons"
        m.top.navAction = {
            type: "push",
            comp: "ContentList",
            params: {
                mode: "episodes",
                showName: m.top.showName,
                seasonNumber: item.number,
                serverURL: m.top.serverURL
            }
        }
    Else If mode = "episodes" Or mode = "videos" Or mode = "recent"
        m.top.navAction = {type: "play", videoData: item}
    End If
End Sub

' Thumbnail grid selection – opens a folder or plays a video.
Sub onThumbGridSelected()
    idx = m.thumbGrid.itemSelected
    If idx < 0 Or idx >= m.items.Count() Then Return
    item = m.items[idx]
    If item.isFolder <> Invalid
        m.top.navAction = {
            type: "push",
            comp: "ContentList",
            params: {
                mode: "videos",
                videoType: m.top.videoType,
                dirID: item.dir.ToStr(),
                folderPath: item.path,
                folderLabel: item.name
            }
        }
        Return
    End If
    m.top.navAction = {type: "play", videoData: item}
End Sub

Sub handleMenuSelect(item As Object)
    action = item.menuAction
    serverURL = m.top.serverURL

    If action = "recent"
        m.top.navAction = {
            type: "push",
            comp: "ContentList",
            params: {mode: "recent", serverURL: serverURL}
        }
    Else If action = "shows"
        m.top.navAction = {
            type: "push",
            comp: "ContentList",
            params: {mode: "shows", serverURL: serverURL}
        }
    Else If action = "videos"
        m.top.navAction = {
            type: "push",
            comp: "ContentList",
            params: {
                mode: "videos",
                videoType: item.videoType,
                serverURL: serverURL
            }
        }
    Else If action = "search"
        m.top.navAction = {
            type: "push",
            comp: "Search",
            params: {serverURL: serverURL}
        }
    Else If action = "random"
        ' Fetch a random video asynchronously then play it.
        m.statusLabel.text = "Picking a random video…"
        m.randomTask = CreateObject("roSGNode", "HttpTask")
        m.randomTask.url = serverURL + "/api/random"
        m.randomTask.ObserveField("result", "onRandomResult")
        m.randomTask.ObserveField("errMsg",  "onRandomError")
        m.randomTask.control = "RUN"
    Else If action = "reconnect"
        m.top.navAction = {type: "push", comp: "Connect", params: {}}
    Else If action = "update"
        startUpdate()
    Else If action = "changeServer"
        m.top.navAction = {type: "push", comp: "ServerSetup", params: {}}
    End If
End Sub

Sub onRandomResult()
    video = ParseJSON(m.randomTask.result)
    m.statusLabel.text = ""
    If video = Invalid
        m.statusLabel.text = "Could not fetch random video."
        Return
    End If
    m.top.navAction = {type: "play", videoData: video}
End Sub

Sub onRandomError()
    m.statusLabel.text = "Can't reach your PC. Choose Reconnect to PC."
End Sub

' ── Key handling ──────────────────────────────────────────────────────────────

Function onKeyEvent(key As String, press As Boolean) As Boolean
    If press And key = "back"
        m.top.navAction = {type: "back"}
        Return True
    End If
    Return False
End Function
