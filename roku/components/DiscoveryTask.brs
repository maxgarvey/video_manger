' components/DiscoveryTask.brs
'
' The UDP ports and messages must match access.go on the server.

Sub init()
    m.top.functionName = "findServer"
End Sub

Sub findServer()
    saved = m.top.savedURL

    If m.top.mode = "check"
        server = askServer(saved, 4000)
        If server = Invalid Then m.top.failed = True Else publish(server)
        Return
    End If

    If m.top.mode = "list"
        m.top.status = "Looking for servers…"
        found = searchNetwork("")
        ' A server can be reachable without answering broadcasts.
        If saved <> "" And Not hasURL(found, saved)
            server = askServer(saved, 2500)
            If server <> Invalid Then found.Push(server)
        End If
        If found.Count() = 0 Then m.top.failed = True Else m.top.servers = found
        Return
    End If

    m.top.status = "Connecting to your PC…"
    If trySaved(2500) Then Return

    m.top.status = "Looking for your PC…"
    found = searchNetwork(m.top.savedID)
    If settle(found) Then Return

    ' No need to wake a computer that is already answering for another library.
    If m.top.savedMACs <> "" And Not hasHost(found, hostOf(saved))
        m.top.status = "Waking up your PC… this can take a minute."
        started = CreateObject("roTimespan")
        started.Mark()
        While started.TotalSeconds() < 60
            sendWakeUp(m.top.savedMACs)
            found = searchNetwork(m.top.savedID)
            If settle(found) Then Return
            If trySaved(2000) Then Return
        End While
    End If

    If m.top.offerOthers And found.Count() > 0
        m.top.servers = found
    Else
        m.top.failed = True
    End If
End Sub

Sub publish(server As Object)
    m.top.macs = server.macs
    m.top.serverID = server.id
    m.top.url = server.url    ' last: this is what the caller observes
End Sub

' Connects to the saved address, unless another library has taken it over.
Function trySaved(timeoutMs As Integer) As Boolean
    If m.top.savedURL = "" Then Return False
    server = askServer(m.top.savedURL, timeoutMs)
    If server = Invalid Then Return False
    If m.top.savedID <> "" And server.id <> "" And server.id <> m.top.savedID Then Return False
    publish(server)
    Return True
End Function

' Decides between the servers found, if that is possible without guessing.
Function settle(found As Object) As Boolean
    If m.top.savedID <> ""
        For Each server In found
            If server.id = m.top.savedID
                publish(server)
                Return True
            End If
        End For
        Return False
    End If
    If found.Count() = 1
        publish(found[0])
        Return True
    End If
    If found.Count() > 1 And m.top.offerOthers
        m.top.servers = found
        Return True
    End If
    Return False
End Function

Function hasURL(found As Object, url As String) As Boolean
    For Each server In found
        If server.url = url Then Return True
    End For
    Return False
End Function

Function hasHost(found As Object, host As String) As Boolean
    For Each server In found
        If hostOf(server.url) = host Then Return True
    End For
    Return False
End Function

' "http://192.168.1.5:8080" → "192.168.1.5"
Function hostOf(url As String) As String
    parts = url.Tokenize("/")
    If parts.Count() < 2 Then Return ""
    Return parts[1].Tokenize(":")[0]
End Function

' Describes the Video Manger server at url, or returns Invalid if there is none.
Function askServer(url As String, timeoutMs As Integer) As Dynamic
    port = CreateObject("roMessagePort")
    http = CreateObject("roUrlTransfer")
    http.SetMessagePort(port)
    http.SetUrl(url + "/info")
    If Not http.AsyncGetToString() Then Return Invalid

    msg = Wait(timeoutMs, port)
    If Type(msg) <> "roUrlEvent"
        http.AsyncCancel()
        Return Invalid
    End If
    If msg.GetResponseCode() <> 200 Then Return Invalid

    info = ParseJSON(msg.GetString())
    If Type(info) <> "roAssociativeArray" Then Return Invalid
    If info.app = Invalid Or info.app <> "video-manger" Then Return Invalid

    ' Servers before 1.6 send no id, name or host.
    server = {url: url, macs: "", id: "", name: "Video Manger", host: ""}
    If info.macs <> Invalid Then server.macs = info.macs.Join(",")
    If info.id   <> Invalid Then server.id   = info.id
    If info.name <> Invalid Then server.name = info.name
    If info.host <> Invalid Then server.host = info.host
    Return server
End Function

' Broadcasts a query and describes every server that replies. Returns early
' once the one with wantedID has.
Function searchNetwork(wantedID As String) As Object
    found = []
    port = CreateObject("roMessagePort")
    udp = openBroadcastSocket(8089)
    If udp = Invalid Then Return found
    udp.SetMessagePort(port)
    udp.NotifyReadable(True)

    asked = {}
    For attempt = 1 To 3
        If attempt = 3 And found.Count() > 0 Then Exit For
        For udpPort = 8089 To 8098    ' one for each server on a computer
            dest = CreateObject("roSocketAddress")
            dest.SetAddress("255.255.255.255:" + udpPort.ToStr())
            udp.SetSendToAddress(dest)
            udp.SendStr("VIDEO_MANGER_DISCOVER")
        End For
        timer = CreateObject("roTimespan")
        timer.Mark()
        While timer.TotalMilliseconds() < 1000
            If Not udp.IsReadable() Then Wait(200, port)
            If udp.IsReadable()
                reply = udp.ReceiveStr(256)
                parts = reply.Tokenize(" ")
                If parts.Count() >= 2 And parts[0] = "VIDEO_MANGER"
                    sender = udp.GetReceivedFromAddress().GetAddress()
                    url = "http://" + sender.Tokenize(":")[0] + ":" + parts[1]
                    If Not asked.DoesExist(url)
                        asked[url] = True
                        server = askServer(url, 2500)
                        If server <> Invalid
                            found.Push(server)
                            If wantedID <> "" And server.id = wantedID
                                udp.Close()
                                Return found
                            End If
                        End If
                    End If
                End If
            End If
        End While
    End For
    udp.Close()
    Return found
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
