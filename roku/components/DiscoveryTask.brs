' components/DiscoveryTask.brs
'
' The UDP port and messages must match access.go on the server.

Sub init()
    m.top.functionName = "findServer"
End Sub

Sub findServer()
    saved = m.top.savedURL
    m.top.status = "Connecting to your PC…"
    If saved <> "" And tryServer(saved, 2500) Then Return

    m.top.status = "Looking for your PC…"
    If searchNetwork(3) Then Return

    If m.top.savedMACs <> ""
        m.top.status = "Waking up your PC… this can take a minute."
        started = CreateObject("roTimespan")
        started.Mark()
        While started.TotalSeconds() < 60
            sendWakeUp(m.top.savedMACs)
            If searchNetwork(2) Then Return
            If saved <> "" And tryServer(saved, 2000) Then Return
        End While
    End If

    m.top.failed = True
End Sub

' Checks that a Video Manger server answers at url; publishes it if so.
Function tryServer(url As String, timeoutMs As Integer) As Boolean
    port = CreateObject("roMessagePort")
    http = CreateObject("roUrlTransfer")
    http.SetMessagePort(port)
    http.SetUrl(url + "/info")
    If Not http.AsyncGetToString() Then Return False

    msg = Wait(timeoutMs, port)
    If Type(msg) <> "roUrlEvent"
        http.AsyncCancel()
        Return False
    End If
    If msg.GetResponseCode() <> 200 Then Return False

    info = ParseJSON(msg.GetString())
    If Type(info) <> "roAssociativeArray" Or info.app <> "video-manger" Then Return False

    macs = ""
    If info.macs <> Invalid Then macs = info.macs.Join(",")
    m.top.macs = macs
    m.top.url = url    ' last: this is what the caller observes
    Return True
End Function

' Broadcasts a query and tries every server that replies.
Function searchNetwork(attempts As Integer) As Boolean
    port = CreateObject("roMessagePort")
    udp = openBroadcastSocket(8089)
    If udp = Invalid Then Return False
    udp.SetMessagePort(port)
    udp.NotifyReadable(True)

    For i = 1 To attempts
        udp.SendStr("VIDEO_MANGER_DISCOVER")
        timer = CreateObject("roTimespan")
        timer.Mark()
        While timer.TotalMilliseconds() < 1000
            Wait(200, port)
            If udp.IsReadable()
                reply = udp.ReceiveStr(256)
                parts = reply.Tokenize(" ")
                If parts.Count() >= 2 And parts[0] = "VIDEO_MANGER"
                    sender = udp.GetReceivedFromAddress().GetAddress()
                    ip = sender.Tokenize(":")[0]
                    If tryServer("http://" + ip + ":" + parts[1], 2500)
                        udp.Close()
                        Return True
                    End If
                End If
            End If
        End While
    End For
    udp.Close()
    Return False
End Function

' Sends a Wake-on-LAN packet: 6 bytes of FF, then the address 16 times.
Sub sendWakeUp(macs As String)
    udp = openBroadcastSocket(9)
    If udp = Invalid Then Return
    For Each mac In macs.Tokenize(",")
        hex = ""
        For Each part In mac.Tokenize(":")
            hex = hex + part
        End For
        If Len(hex) = 12
            packet = "FFFFFFFFFFFF"
            For i = 1 To 16
                packet = packet + hex
            End For
            bytes = CreateObject("roByteArray")
            bytes.FromHexString(packet)
            udp.Send(bytes, 0, bytes.Count())
        End If
    End For
    udp.Close()
End Sub

Function openBroadcastSocket(destPort As Integer) As Dynamic
    udp = CreateObject("roDatagramSocket")
    If udp = Invalid Then Return Invalid
    udp.SetBroadcast(True)
    dest = CreateObject("roSocketAddress")
    dest.SetAddress("255.255.255.255:" + destPort.ToStr())
    udp.SetSendToAddress(dest)
    Return udp
End Function
