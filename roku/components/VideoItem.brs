' components/VideoItem.brs
' ItemComponent for the MarkupGrid in ContentList.

Sub init()
    m.titleLbl = m.top.FindNode("titleLbl")
    m.detailLbl = m.top.FindNode("detailLbl")
    m.folder    = m.top.FindNode("folder")
    m.thumb    = m.top.FindNode("thumb")
    m.focusBg  = m.top.FindNode("focusBg")
End Sub

Sub onContentSet()
    content = m.top.itemContent
    If content = Invalid Then Return

    m.titleLbl.text  = content.title
    m.detailLbl.text = content.description
    ' Without a second line, centre the title.
    If content.description = "" Then m.titleLbl.translation = [184, 30] Else m.titleLbl.translation = [184, 10]
    m.folder.visible = content.isFolder

    thumbURL = content.HDGRIDPOSTERURL
    If thumbURL <> Invalid And thumbURL <> ""
        m.thumb.uri = thumbURL
    Else
        m.thumb.uri = ""
    End If
End Sub

Sub onFocusChange()
    If m.top.focusPercent > 0.5
        m.focusBg.color  = "0x2B6CB0FF"    ' same as images/focus.png
        m.titleLbl.color = "0xFFFFFFFF"
        m.detailLbl.color = "0xFFFFFFFF"
    Else
        m.focusBg.color  = "0x00000000"
        m.titleLbl.color = "0xCCCCCCFF"
        m.detailLbl.color = "0x999999FF"
    End If
End Sub
