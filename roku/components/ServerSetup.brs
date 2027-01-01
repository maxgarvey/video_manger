' components/ServerSetup.brs
'
' First-run server URL entry screen.
'
' Uses a Keyboard node (inline widget) for text input.  KeyboardDialog requires
' Scene-level placement and cannot receive focus when added to a Group child.
'
' Focus is given to the Keyboard in onActivated(), which is called by MainScene
' after AppendChild — SetFocus has no effect before the node is in the scene tree.

Sub init()
    m.errorLabel = m.top.FindNode("errorLabel")
    m.keyboard   = m.top.FindNode("keyboard")
    m.task       = Invalid
End Sub

' Called by MainScene after AppendChild — safe to call SetFocus here.
Sub onActivated()
    If Not m.top.isActive Then Return
    If m.keyboard.text = ""
        m.keyboard.text = m.top.serverURL
        If m.keyboard.text = "" Then m.keyboard.text = "http://192.168."
    End If
    m.keyboard.SetFocus(True)
End Sub

' ── Key handling ──────────────────────────────────────────────────────────────
'
' The Keyboard node consumes D-pad and OK for character input.  We catch PLAY
' (the remote's play button) for form submission since OK is taken by the widget.
' BACK returns to the previous screen.

Function onKeyEvent(key As String, press As Boolean) As Boolean
    If Not press Then Return False

    If key = "play"
        validateAndSave(m.keyboard.text)
        Return True
    End If

    If key = "back"
        m.top.navAction = {type: "back"}
        Return True
    End If

    Return False
End Function

' ── Validation ────────────────────────────────────────────────────────────────

Sub validateAndSave(serverURL As String)
    If m.task <> Invalid Then Return    ' still checking
    serverURL = serverURL.Trim()
    If serverURL = ""
        showError("Please enter an address.")
        Return
    End If
    If Instr(1, serverURL, "://") = 0 Then serverURL = "http://" + serverURL
    ' Strip trailing slash for consistency.
    If Right(serverURL, 1) = "/" Then serverURL = Left(serverURL, Len(serverURL) - 1)

    ' Keep the address that works until this one has been seen to.
    m.errorLabel.color = "0xCCCCCCFF"
    m.errorLabel.text  = "Checking…"
    m.task = CreateObject("roSGNode", "DiscoveryTask")
    m.task.mode     = "check"
    m.task.savedURL = serverURL
    m.task.ObserveField("url",    "onFound")
    m.task.ObserveField("failed", "onFailed")
    m.task.control = "RUN"
End Sub

Sub onFound()
    task = m.task
    m.task = Invalid
    If Not m.top.isActive Then Return    ' the viewer went back meanwhile
    m.top.navAction = {type: "serverSaved", serverURL: task.url, serverMACs: task.macs, serverID: task.serverID}
End Sub

Sub onFailed()
    m.task = Invalid
    showError("No Video Manger answered there. Check the address, including the number after the colon, and that it's running.")
End Sub

Sub showError(msg As String)
    m.errorLabel.color = "0xFF6666FF"
    m.errorLabel.text  = msg
End Sub
