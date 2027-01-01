' source/api.brs
'
' HTTP helpers for the Video Manger JSON API.
' These are plain BrightScript functions (not component methods) so they can be
' included by any component via <script uri="pkg:/source/api.brs" />.
'
' All network calls are synchronous.  Call them only from Task nodes or from
' init() when the component is first loaded (never from the render thread of a
' visible component – that would block the UI).

' ---------------------------------------------------------------------------
' httpGetJSON(url As String) As Dynamic
'
' Performs an HTTP GET, parses the response body as JSON, and returns the
' parsed value (Array or AssocArray).  Returns Invalid on any error.
' ---------------------------------------------------------------------------
Function httpGetJSON(url As String) As Dynamic
    http = CreateObject("roUrlTransfer")
    If http = Invalid
        Print "api.brs: could not create roUrlTransfer"
        Return Invalid
    End If

    http.SetUrl(url)

    ' Trust the standard Roku CA bundle so HTTPS works against servers that
    ' have a valid certificate.  Also works fine for plain HTTP.
    http.SetCertificatesFile("common:/certs/ca-bundle.crt")

    ' Enable gzip for responses – reduces bandwidth on large episode lists.
    http.AddHeader("Accept-Encoding", "gzip")
    http.AddHeader("Accept", "application/json")

    response = http.GetToString()

    If response = "" Or response = Invalid
        Print "api.brs: empty response from "; url
        Return Invalid
    End If

    parsed = ParseJSON(response)
    If parsed = Invalid
        Print "api.brs: JSON parse failed for "; url; " body="; Left(response, 200)
        Return Invalid
    End If

    Return parsed
End Function

' ---------------------------------------------------------------------------
' httpPost(url As String, body As String) As Boolean
'
' Performs an HTTP POST with application/x-www-form-urlencoded body.
' Returns True on HTTP 2xx, False otherwise.
' ---------------------------------------------------------------------------
Function httpPost(url As String, body As String) As Boolean
    http = CreateObject("roUrlTransfer")
    If http = Invalid
        Print "api.brs: could not create roUrlTransfer for POST"
        Return False
    End If

    http.SetUrl(url)
    http.SetCertificatesFile("common:/certs/ca-bundle.crt")
    http.AddHeader("Content-Type", "application/x-www-form-urlencoded")

    ' PostFromString returns the HTTP status code as an integer.
    statusCode = http.PostFromString(body)

    ' Treat any 2xx code as success.
    success = (statusCode >= 200 And statusCode < 300)
    If Not success
        Print "api.brs: POST "; url; " returned status "; statusCode.ToStr()
    End If
    Return success
End Function

' ---------------------------------------------------------------------------
' urlEncode(s As String) As String
'
' Percent-encodes a string so it is safe to embed in a URL path segment or
' query value (RFC 3986). Done by hand because roUrlTransfer.Escape() is not
' available on the render thread, where the UI components build their URLs.
' ---------------------------------------------------------------------------
Function urlEncode(s As String) As String
    bytes = CreateObject("roByteArray")
    bytes.FromAsciiString(s) ' UTF-8 bytes
    hexDigits = "0123456789ABCDEF"
    out = ""
    For Each b In bytes
        If (b >= 48 And b <= 57) Or (b >= 65 And b <= 90) Or (b >= 97 And b <= 122) Or b = 45 Or b = 46 Or b = 95 Or b = 126
            out = out + Chr(b)
        Else
            out = out + "%" + Mid(hexDigits, (b \ 16) + 1, 1) + Mid(hexDigits, (b Mod 16) + 1, 1)
        End If
    End For
    Return out
End Function

' ---------------------------------------------------------------------------
' versionQuery() As String
'
' Tells the PC which version of the channel this is, so it can offer updates.
' ---------------------------------------------------------------------------
Function versionQuery() As String
    Return "?version=" + CreateObject("roAppInfo").GetVersion()
End Function

' ---------------------------------------------------------------------------
' formatDuration(seconds As Float) As String
'
' Converts a duration in seconds to a human-readable "H:MM:SS" or "M:SS"
' string, e.g. 3723.0 → "1:02:03".
' ---------------------------------------------------------------------------
Function formatDuration(seconds As Float) As String
    total = Int(seconds)
    sec = total Mod 60
    mins = (total \ 60) Mod 60
    hrs = total \ 3600

    secStr  = Right("0" + Str(sec).Trim(), 2)
    minsStr = Right("0" + Str(mins).Trim(), 2)

    If hrs > 0
        Return Str(hrs).Trim() + ":" + minsStr + ":" + secStr
    Else
        Return Str(mins).Trim() + ":" + secStr
    End If
End Function

' ---------------------------------------------------------------------------
' videoTitle(v As Object) As String
' videoDetail(v As Object) As String
'
' The two lines describing a video in a list, e.g. "Iron Man (2008)" and
' "2:06:03  ·  Movies / Marvel". Servers before 1.6 send no display_title or
' folder, so these fall back to what they do send.
' ---------------------------------------------------------------------------
Function videoTitle(v As Object) As String
    If v.display_title <> Invalid And v.display_title <> "" Then Return v.display_title
    If v.title <> Invalid Then Return v.title
    Return ""
End Function

Function videoDetail(v As Object) As String
    parts = []
    If v.duration_s <> Invalid And v.duration_s > 0 Then parts.Push(formatDuration(v.duration_s))
    place = v.folder
    If place = Invalid Then place = v.location
    If place <> Invalid And place <> "" Then parts.Push(place)
    Return parts.Join("  ·  ")
End Function

' ---------------------------------------------------------------------------
' videoRows(rows As Object) As Object
'
' Builds the ContentNode tree shown by a MarkupGrid of VideoItem cells.
' rows is an array of {title, detail, thumb, isFolder}; only title is required.
' ---------------------------------------------------------------------------
Function videoRows(rows As Object) As Object
    root = CreateObject("roSGNode", "ContentNode")
    For Each row In rows
        item = root.CreateChild("ContentNode")
        item.title = row.title
        If row.detail <> Invalid Then item.description = row.detail
        If row.thumb <> Invalid Then item.HDGRIDPOSTERURL = row.thumb
        item.AddFields({isFolder: row.isFolder <> Invalid})
    End For
    Return root
End Function
