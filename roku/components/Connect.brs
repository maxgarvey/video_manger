' components/Connect.brs

Sub init()
    m.status = m.top.FindNode("status")
    m.hint   = m.top.FindNode("hint")
    m.task   = Invalid
End Sub

Sub onActivated()
    If Not m.top.isActive Then Return
    m.top.SetFocus(True)
    startSearch()
End Sub

Sub startSearch()
    stopSearch()
    m.hint.visible = False
    m.status.text = "Connecting to your PC…"
    m.task = CreateObject("roSGNode", "DiscoveryTask")
    m.task.savedURL  = m.top.serverURL
    m.task.savedMACs = m.top.serverMACs
    m.task.ObserveField("status", "onStatus")
    m.task.ObserveField("url",    "onFound")
    m.task.ObserveField("failed", "onFailed")
    m.task.control = "RUN"
End Sub

Sub stopSearch()
    If m.task = Invalid Then Return
    m.task.UnobserveField("status")
    m.task.UnobserveField("url")
    m.task.UnobserveField("failed")
    m.task.control = "STOP"
    m.task = Invalid
End Sub

Sub onStatus()
    If m.task <> Invalid Then m.status.text = m.task.status
End Sub

Sub onFound()
    If m.task = Invalid Then Return
    url  = m.task.url
    macs = m.task.macs
    stopSearch()
    m.top.navAction = {type: "serverSaved", serverURL: url, serverMACs: macs}
End Sub

Sub onFailed()
    m.task = Invalid
    m.status.text = "Couldn't find your PC. Check that it's on, connected to the same network, and that Video Manger is running."
    m.hint.visible = True
End Sub

Function onKeyEvent(key As String, press As Boolean) As Boolean
    If Not press Then Return False
    If key = "OK"
        If m.task = Invalid Then startSearch()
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
