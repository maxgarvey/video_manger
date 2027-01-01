' components/HomeCard.brs
' ItemComponent for the RowList in ContentList.

Sub init()
    m.focusBg   = m.top.FindNode("focusBg")
    m.thumb     = m.top.FindNode("thumb")
    m.barBg     = m.top.FindNode("barBg")
    m.bar       = m.top.FindNode("bar")
    m.titleLbl  = m.top.FindNode("titleLbl")
    m.detailLbl = m.top.FindNode("detailLbl")
End Sub

Sub onContentSet()
    content = m.top.itemContent
    If content = Invalid Then Return
    m.titleLbl.text  = content.title
    m.detailLbl.text = content.description
    m.thumb.uri      = content.HDGRIDPOSTERURL
    percent = 0
    If content.HasField("percent") Then percent = content.percent
    m.barBg.visible = (percent > 0)
    m.bar.width = Int(278 * percent / 100)
End Sub

Sub onFocusChange()
    If m.top.focusPercent > 0.5 And m.top.rowHasFocus And m.top.rowListHasFocus
        m.focusBg.color   = "0x2B6CB0FF"    ' same as images/focus.png
        m.titleLbl.color  = "0xFFFFFFFF"
        m.detailLbl.color = "0xFFFFFFFF"
    Else
        m.focusBg.color   = "0x00000000"
        m.titleLbl.color  = "0xCCCCCCFF"
        m.detailLbl.color = "0x999999FF"
    End If
End Sub
