' components/HttpTask.brs
'
' Runs on a Task thread, so waiting here doesn't hold up the screen.

Sub init()
    m.top.functionName = "runCPUTask"
End Sub

Sub runCPUTask()
    Print "HttpTask: start url="; m.top.url; " method="; m.top.method
    http = CreateObject("roUrlTransfer")
    If http = Invalid
        m.top.errMsg = "Could not create roUrlTransfer"
        Print "HttpTask: ERROR could not create roUrlTransfer"
        Return
    End If

    port = CreateObject("roMessagePort")
    http.SetMessagePort(port)
    http.SetUrl(m.top.url)
    http.SetCertificatesFile("common:/certs/ca-bundle.crt")

    isPost = (m.top.method = "POST")
    If isPost
        http.AddHeader("Content-Type", "application/x-www-form-urlencoded")
        started = http.AsyncPostFromString(m.top.body)
    Else
        http.AddHeader("Accept", "application/json")
        started = http.AsyncGetToString()
    End If

    ' Without a limit, a sleeping PC would keep the viewer waiting much longer.
    msg = Invalid
    If started Then msg = Wait(m.top.timeout * 1000, port)
    code = -1    ' like Roku's own codes for failed connections
    If Type(msg) = "roUrlEvent"
        code = msg.GetResponseCode()
    Else
        http.AsyncCancel()
    End If
    m.top.reached = (code > 0)
    ok = (code >= 200 And code < 300)

    If isPost
        m.top.status = code
        If Not ok Then m.top.errMsg = "POST " + m.top.url + " returned " + code.ToStr()
        Return
    End If

    If Not ok
        m.top.errMsg = "GET " + m.top.url + " returned " + code.ToStr()
        Return
    End If
    response = msg.GetString()
    If response = "" Or response = Invalid
        m.top.errMsg = "Empty response from " + m.top.url
        Return
    End If

    ' Validate the JSON before sending it back, but pass the raw string
    ' because SceneGraph has no "dynamic" field type that holds both
    ' arrays and associative arrays.
    If ParseJSON(response) = Invalid
        m.top.errMsg = "JSON parse error from " + m.top.url + " body=" + Left(response, 120)
        Return
    End If
    Print "HttpTask: GET success, setting result"
    m.top.result = response
End Sub
