' components/Player.brs
'
' Lifecycle:
'   1.  videoData field is set by MainScene when the component is pushed.
'   2.  requestPlayback() asks the server how to play it; onPlaybackPlan() starts.
'   3.  The progress timer fires every 10 s to POST the current position.
'   4.  When playback finishes (state = "finished"), we POST /watched, which
'       also resets progress, then fire navAction back.
'   5.  If the user presses Back, we stop playback, POST the current position,
'       and fire navAction back.
'
' Key handling (Player Group holds focus, not the Video node):
'   Up          – toggle the info/rating overlay
'   Down        – dismiss the overlay; hidden: start over, while that is offered
'   Left/Right  – overlay visible: move between Like, Fav and Subtitles;
'                 hidden: seek −10 s / +30 s
'   OK          – overlay visible: use the selected button; hidden: pause/play
'   Play        – pause/play (always)
'   Fwd / Rev   – seek ±30 s / ±10 s (always)
'   Replay      – seek −20 s (always)
'   *           – next subtitle track / off
'   Back        – stop, save progress, navAction back
'   OK and Play try again while an error is shown.
'
' All HTTP calls use HttpTask so they run on a background thread and never
' block playback or the UI render thread.

Sub init()
    m.video         = m.top.FindNode("video")
    m.progressTimer = m.top.FindNode("progressTimer")
    m.overlayTimer  = m.top.FindNode("overlayTimer")

    ' ── Colours for the rating buttons ──────────────────────────────────────
    ' Normal (unfocused, not active)
    m.LIKE_BG_NORMAL  = "0x1e1e1eFF"
    m.LIKE_FG_NORMAL  = "0x888888FF"
    m.FAV_BG_NORMAL   = "0x1e1e1eFF"
    m.FAV_FG_NORMAL   = "0x888888FF"
    ' Focused but not yet toggled on
    m.LIKE_BG_FOCUS   = "0x223322FF"
    m.LIKE_FG_FOCUS   = "0xAAFFAAFF"
    m.FAV_BG_FOCUS    = "0x332800FF"
    m.FAV_FG_FOCUS    = "0xFFEE88FF"
    ' Active (rating is set)
    m.LIKE_BG_ACTIVE  = "0x2a4a2aFF"
    m.LIKE_FG_ACTIVE  = "0x88FF88FF"
    m.FAV_BG_ACTIVE   = "0x4a3a00FF"
    m.FAV_FG_ACTIVE   = "0xFFCC00FF"

    ' Overlay label / rect nodes
    m.infoOverlay   = m.top.FindNode("infoOverlay")
    m.ovShow        = m.top.FindNode("ovShow")
    m.ovTitle       = m.top.FindNode("ovTitle")
    m.ovEp          = m.top.FindNode("ovEp")
    m.ovMeta        = m.top.FindNode("ovMeta")
    m.ovActors      = m.top.FindNode("ovActors")
    m.ovPosition    = m.top.FindNode("ovPosition")
    m.ovProgressBg  = m.top.FindNode("ovProgressBg")
    m.ovProgressFill= m.top.FindNode("ovProgressFill")
    m.likeBtnBg     = m.top.FindNode("likeBtnBg")
    m.likeBtnLbl    = m.top.FindNode("likeBtnLbl")
    m.favBtnBg      = m.top.FindNode("favBtnBg")
    m.favBtnLbl     = m.top.FindNode("favBtnLbl")

    m.videoID       = Invalid
    m.serverURL     = ""
    m.overlayVisible= False
    m.ratingFocus   = 0    ' 0 = Like, 1 = Fav, 2 = Subtitles
    m.currentRating = 0    ' 0 = none, 1 = like, 2 = fav

    m.planTask      = Invalid
    m.subs          = Invalid
    m.subIndex      = -1     ' index into m.subs, -1 = off
    m.burn          = -1     ' picture-based track drawn in by the PC
    m.forceConvert  = False  ' the original file failed to play
    m.mode          = ""
    m.startPos      = -1.0   ' resume position; negative until known
    m.started       = False
    m.reloading     = False
    m.canRetry      = False  ' an error is shown that OK can retry
    m.resumed       = False  ' part-way start not yet announced
    m.offerRestart  = False  ' just announced; Down starts over
    m.captionMode   = m.video.globalCaptionMode    ' restored on exit

    m.subBtnBg      = m.top.FindNode("subBtnBg")
    m.subBtnLbl     = m.top.FindNode("subBtnLbl")
    m.messageBox    = m.top.FindNode("messageBox")
    m.message       = m.top.FindNode("message")
    m.toastBox      = m.top.FindNode("toastBox")
    m.toast         = m.top.FindNode("toast")
    m.toastTimer    = m.top.FindNode("toastTimer")
    m.toastTimer.ObserveField("fire", "onToastTimer")

    m.video.ObserveField("state", "onVideoState")
    m.progressTimer.ObserveField("fire", "onProgressTimer")
    m.overlayTimer.ObserveField("fire", "onOverlayTimer")
End Sub

' Called by MainScene after AppendChild.
' We focus the Player Group itself (not the Video node) so that all key
' events come directly to our onKeyEvent handler for full control.
Sub onActivated()
    If Not m.top.isActive Then Return
    m.top.SetFocus(True)
End Sub

' ── Field handlers ────────────────────────────────────────────────────────────

Sub onVideoDataChange()
    videoData = m.top.videoData
    serverURL = m.top.serverURL

    If videoData = Invalid Or serverURL = "" Or serverURL = Invalid
        Return
    End If

    ' Both serverURL and videoData trigger this; start each video only once.
    If m.videoID <> Invalid And m.videoID = videoData.id Then Return

    m.serverURL = serverURL
    m.videoID   = videoData.id

    ' Initialise rating state from the API payload.
    m.currentRating = 0
    If videoData.rating <> Invalid
        m.currentRating = videoData.rating
    End If

    ' Pre-populate overlay labels so they're ready when Up is pressed.
    populateOverlayLabels(videoData)
    updateRatingVisual()

    showMessage("Loading…")
    requestPlayback()
End Sub

' ── Starting playback ─────────────────────────────────────────────────────────
'
' The server decides whether the file can be played as is or must be converted.

Sub requestPlayback()
    url = m.serverURL + "/api/videos/" + m.videoID.ToStr() + "/playback?caps=" + deviceCaps()
    If m.burn >= 0 Then url = url + "&burn=" + m.burn.ToStr()
    If m.forceConvert Then url = url + "&force=hls"
    m.planTask = CreateObject("roSGNode", "HttpTask")
    m.planTask.url = url
    m.planTask.ObserveField("result", "onPlaybackPlan")
    m.planTask.ObserveField("errMsg", "onPlaybackPlanError")
    m.planTask.control = "RUN"
End Sub

' Codecs this Roku and the TV or receiver attached to it can handle.
Function deviceCaps() As String
    info = CreateObject("roDeviceInfo")
    caps = []
    If info.CanDecodeVideo({Codec: "hevc"}).Result Then caps.Push("hevc")
    For Each codec In ["ac3", "eac3", "dts"]
        If info.CanDecodeAudio({Codec: codec}).Result Or info.CanDecodeAudio({Codec: codec, PassThru: 1}).Result
            caps.Push(codec)
        End If
    End For
    If info.CanDecodeAudio({Codec: "aac", ChCnt: 6}).Result Then caps.Push("aac6")
    Return caps.Join(",")
End Function

Sub onPlaybackPlanError()
    showRetry("Can't reach your PC.")
End Sub

Sub onPlaybackPlan()
    plan = ParseJSON(m.planTask.result)
    If plan = Invalid
        showRetry("Can't reach your PC.")
        Return
    End If
    If plan.error <> Invalid And plan.error <> ""
        showRetry(plan.error)
        Return
    End If

    m.subs = plan.subtitles
    If m.subs = Invalid Then m.subs = []
    If m.startPos < 0    ' first request for this video
        m.startPos = 0
        If plan.position_s > 30
            m.startPos = plan.position_s
            m.resumed = True
        End If
        m.subIndex = preferredSubtitle()
        If m.subIndex >= 0 And m.subs[m.subIndex].burn >= 0
            m.burn = m.subs[m.subIndex].burn
            requestPlayback()
            Return
        End If
    End If
    m.mode = plan.mode
    Print "Player: mode="; plan.mode; " reason="; plan.reason

    content = CreateObject("roSGNode", "ContentNode")
    content.url          = m.serverURL + plan.url
    content.streamFormat = plan.stream_format
    content.title        = videoTitle(m.top.videoData)
    If plan.duration_s > 0 Then content.length = Int(plan.duration_s)
    If m.startPos > 0 Then content.playStart = Int(m.startPos)

    tracks = []
    For Each t In m.subs
        If t.url <> Invalid And t.url <> ""
            tracks.Push({TrackName: m.serverURL + t.url, Language: t.language, Description: t.label})
        End If
    End For
    If tracks.Count() > 0 Then content.subtitleTracks = tracks

    m.video.content = content
    m.video.control = "play"
    applyTextSubtitle()
    updateRatingVisual()
    m.progressTimer.control = "start"
End Sub

' Restart the stream from where the viewer is now.
Sub reloadAtCurrentPosition()
    If m.started And m.video.position <> Invalid Then m.startPos = m.video.position
    m.progressTimer.control = "stop"
    m.reloading = True
    m.video.control = "stop"
    m.reloading = False
    showMessage("Loading…")
    requestPlayback()
End Sub

' ── Subtitles ─────────────────────────────────────────────────────────────────

' Index of the track to start with, honouring the last choice; -1 for none.
' Without that language, only a track that doesn't say what it is will do.
Function preferredSubtitle() As Integer
    section = CreateObject("roRegistrySection", "VideoManger")
    If m.subs.Count() = 0 Or Not section.Exists("subtitleLang") Then Return -1
    lang = section.Read("subtitleLang")
    If lang = "" Then Return -1
    For i = 0 To m.subs.Count() - 1
        If m.subs[i].language = lang Then Return i
    End For
    For i = 0 To m.subs.Count() - 1
        If m.subs[i].language = "und" Then Return i
    End For
    Return -1
End Function

' Off → first track → next track → … → Off
Sub cycleSubtitle()
    If m.planTask = Invalid Or m.subs = Invalid Then Return
    If m.subs.Count() = 0
        showToast("No subtitles for this video")
        Return
    End If
    m.subIndex = m.subIndex + 1
    If m.subIndex >= m.subs.Count() Then m.subIndex = -1

    lang = ""
    burn = -1
    label = "Off"
    If m.subIndex >= 0
        lang  = m.subs[m.subIndex].language
        burn  = m.subs[m.subIndex].burn
        label = m.subs[m.subIndex].label
    End If
    section = CreateObject("roRegistrySection", "VideoManger")
    section.Write("subtitleLang", lang)
    section.Flush()
    showToast("Subtitles: " + label)
    updateRatingVisual()

    If burn <> m.burn
        ' Picture-based tracks are drawn in by the PC, so the stream changes.
        m.burn = burn
        reloadAtCurrentPosition()
    Else
        applyTextSubtitle()
    End If
End Sub

Sub applyTextSubtitle()
    If m.subIndex >= 0 And m.subs[m.subIndex].burn < 0
        m.video.subtitleTrack = m.serverURL + m.subs[m.subIndex].url
        m.video.globalCaptionMode = "On"
    Else
        m.video.globalCaptionMode = "Off"
    End If
End Sub

' ── Messages ──────────────────────────────────────────────────────────────────

Sub showMessage(text As String)
    m.canRetry = False
    m.message.text = text
    m.messageBox.visible = True
End Sub

Sub showRetry(text As String)
    showMessage(text + Chr(10) + "Press OK to try again, or Back to leave.")
    m.canRetry = True
End Sub

Sub retry()
    showMessage("Loading…")
    requestPlayback()
End Sub

Sub hideMessage()
    m.canRetry = False
    m.messageBox.visible = False
End Sub

Sub showToast(text As String, seconds = 2.5 As Float)
    m.offerRestart = False    ' its offer is no longer on screen
    m.toast.text = text
    m.toastTimer.duration = seconds
    m.toastBox.visible = True
    m.toastTimer.control = "stop"
    m.toastTimer.control = "start"
End Sub

Sub onToastTimer()
    m.offerRestart = False
    m.toastBox.visible = False
End Sub

' ── Overlay: populate metadata labels ─────────────────────────────────────────

Sub populateOverlayLabels(v As Dynamic)
    ' Line 1: show name (or title if no show)
    showName = ""
    If v.show <> Invalid And v.show <> ""
        showName = v.show
    End If
    If showName <> ""
        m.ovShow.text = showName
    Else
        m.ovShow.text = videoTitle(v)
    End If

    ' Line 2: episode title in quotes (or video title if show is set)
    episodeTitle = ""
    If v.episode_title <> Invalid And v.episode_title <> ""
        episodeTitle = Chr(34) + v.episode_title + Chr(34)
    Else If showName <> ""
        episodeTitle = Chr(34) + videoTitle(v) + Chr(34)
    End If
    m.ovTitle.text = episodeTitle

    ' Line 3: Season · Episode
    epLine = ""
    If v.season <> Invalid And v.season > 0
        epLine = "Season " + v.season.ToStr()
    End If
    If v.episode <> Invalid And v.episode > 0
        If epLine <> "" Then epLine = epLine + "  ·  "
        epLine = epLine + "Episode " + v.episode.ToStr()
    End If
    m.ovEp.text = epLine

    ' Line 4: Genre · Channel · Studio
    metaParts = []
    If v.genre   <> Invalid And v.genre   <> "" Then metaParts.Push(v.genre)
    If v.channel <> Invalid And v.channel <> "" Then metaParts.Push(v.channel)
    If v.studio  <> Invalid And v.studio  <> "" Then metaParts.Push(v.studio)
    m.ovMeta.text = metaParts.Join("  ·  ")

    ' Line 5: Actors · Air date
    actorsText = ""
    If v.actors <> Invalid And v.actors <> ""
        actorsText = v.actors
    End If
    If v.air_date <> Invalid And v.air_date <> ""
        If actorsText <> ""
            actorsText = actorsText + "  ·  Aired: " + v.air_date
        Else
            actorsText = "Aired: " + v.air_date
        End If
    End If
    m.ovActors.text = actorsText
End Sub

' ── Overlay: show / hide / update ─────────────────────────────────────────────

Sub showOverlay()
    updateOverlayPosition()
    updateRatingVisual()
    m.infoOverlay.visible = True
    m.overlayVisible = True
    ' Auto-dismiss after 5 s.
    m.overlayTimer.control = "stop"
    m.overlayTimer.control = "start"
End Sub

Sub hideOverlay()
    m.infoOverlay.visible = False
    m.overlayVisible = False
    m.overlayTimer.control = "stop"
End Sub

Sub onOverlayTimer()
    hideOverlay()
End Sub

Sub updateOverlayPosition()
    position = m.video.position
    duration = m.video.duration

    If position = Invalid Or duration = Invalid Or duration <= 0
        m.ovPosition.text = ""
        m.ovProgressFill.width = 0
        Return
    End If

    m.ovPosition.text = formatDuration(position) + "  /  " + formatDuration(duration)

    ' Scale progress fill to match the background bar width (1380 px).
    fraction = position / duration
    If fraction > 1.0 Then fraction = 1.0
    If fraction < 0.0 Then fraction = 0.0
    m.ovProgressFill.width = Int(1380 * fraction)
End Sub

Sub updateRatingVisual()
    ' ♥ Like button
    If m.currentRating >= 1
        m.likeBtnBg.color  = m.LIKE_BG_ACTIVE
        m.likeBtnLbl.color = m.LIKE_FG_ACTIVE
    Else If m.ratingFocus = 0
        m.likeBtnBg.color  = m.LIKE_BG_FOCUS
        m.likeBtnLbl.color = m.LIKE_FG_FOCUS
    Else
        m.likeBtnBg.color  = m.LIKE_BG_NORMAL
        m.likeBtnLbl.color = m.LIKE_FG_NORMAL
    End If

    ' ★ Fav button
    If m.currentRating = 2
        m.favBtnBg.color  = m.FAV_BG_ACTIVE
        m.favBtnLbl.color = m.FAV_FG_ACTIVE
    Else If m.ratingFocus = 1
        m.favBtnBg.color  = m.FAV_BG_FOCUS
        m.favBtnLbl.color = m.FAV_FG_FOCUS
    Else
        m.favBtnBg.color  = m.FAV_BG_NORMAL
        m.favBtnLbl.color = m.FAV_FG_NORMAL
    End If

    ' Subtitles button
    label = "Off"
    If m.subs <> Invalid
        If m.subs.Count() = 0 Then label = "None"
        If m.subIndex >= 0 Then label = m.subs[m.subIndex].label
    End If
    m.subBtnLbl.text = "CC  " + label
    If m.ratingFocus = 2
        m.subBtnBg.color  = "0x223344FF"
        m.subBtnLbl.color = "0xAADDFFFF"
    Else If m.subIndex >= 0
        m.subBtnBg.color  = "0x1e3a55FF"
        m.subBtnLbl.color = "0x88CCFFFF"
    Else
        m.subBtnBg.color  = "0x1e1e1eFF"
        m.subBtnLbl.color = "0x888888FF"
    End If
End Sub

' ── Rating ────────────────────────────────────────────────────────────────────

Sub toggleRating(selected As Integer)
    ' Toggle off if already set, otherwise apply.
    newRating = selected
    If m.currentRating = selected Then newRating = 0

    m.currentRating = newRating
    updateRatingVisual()

    ' Reset the auto-dismiss timer so the user can see the visual feedback.
    m.overlayTimer.control = "stop"
    m.overlayTimer.control = "start"

    If m.videoID = Invalid Or m.serverURL = "" Then Return
    url  = m.serverURL + "/videos/" + m.videoID.ToStr() + "/rating"
    body = "rating=" + newRating.ToStr()
    postAsync(url, body)
End Sub

' ── Progress saving ───────────────────────────────────────────────────────────

Sub onProgressTimer()
    saveProgress()
    If m.overlayVisible Then updateOverlayPosition()
End Sub

Sub saveProgress()
    If m.videoID = Invalid Or m.serverURL = "" Then Return
    If Not m.started Then Return    ' don't overwrite the resume point with 0
    position = m.video.position
    If position = Invalid Or position <= 0 Then Return    ' 0 also follows a failure
    url  = m.serverURL + "/videos/" + m.videoID.ToStr() + "/progress"
    body = "position=" + Str(position).Trim()
    postAsync(url, body)
End Sub

Sub postAsync(url As String, body As String)
    task = CreateObject("roSGNode", "HttpTask")
    task.url    = url
    task.method = "POST"
    task.body   = body
    ' A request is dropped when nothing holds its node, and this player may be
    ' about to close, so the scene holds it.
    pending = m.top.GetScene().FindNode("pendingPosts")
    pending.AppendChild(task)
    If pending.GetChildCount() > 6 Then pending.RemoveChildIndex(0)
    task.control = "RUN"
End Sub

' ── Closing ───────────────────────────────────────────────────────────────────

Sub closePlayer()
    m.progressTimer.control = "stop"
    saveProgress()    ' before stopping, which can reset the position
    m.reloading = True    ' ignore state changes from here on
    m.video.control = "stop"
    hideOverlay()
    m.video.globalCaptionMode = m.captionMode
End Sub

Sub onClosing()
    If m.top.closing Then closePlayer()
End Sub

' ── Video state changes ───────────────────────────────────────────────────────

Sub onVideoState()
    state = m.video.state
    If m.reloading Then Return

    If state = "playing"
        m.started = True
        hideMessage()
        If m.resumed
            m.resumed = False
            showToast("Resumed at " + formatDuration(m.startPos) + "  ·  Press Down to start over", 8)
            m.offerRestart = True
        End If
    End If

    If state = "finished"
        m.progressTimer.control = "stop"
        hideOverlay()
        m.video.globalCaptionMode = m.captionMode
        If m.videoID <> Invalid And m.serverURL <> ""
            postAsync(m.serverURL + "/videos/" + m.videoID.ToStr() + "/watched", "")
        End If
        m.top.navAction = {type: "back"}

    Else If state = "error"
        Print "Player: error id="; m.videoID.ToStr(); " code="; m.video.errorCode; " "; m.video.errorMsg
        m.progressTimer.control = "stop"
        hideOverlay()
        If m.mode = "direct" And Not m.forceConvert
            ' The Roku couldn't handle the original after all; convert it.
            m.forceConvert = True
            If m.started Then m.startPos = m.video.position
            showMessage("Converting this video for your TV…")
            requestPlayback()
        Else
            saveProgress()
            If m.started And m.video.position > 0 Then m.startPos = m.video.position
            showRetry("This video couldn't be played.")
        End If
    End If
End Sub

' ── Key handling ─────────────────────────────────────────────────────────────

Function onKeyEvent(key As String, press As Boolean) As Boolean
    If Not press Then Return False

    ' Back always exits the player.
    If key = "back"
        closePlayer()
        m.top.navAction = {type: "back"}
        Return True
    End If

    If m.canRetry And (key = "OK" Or key = "play")
        retry()
        Return True
    End If

    ' * button: switch subtitles without opening the overlay.
    If key = "options"
        cycleSubtitle()
        Return True
    End If

    ' Up: toggle info/rating overlay.
    If key = "up"
        If m.overlayVisible
            hideOverlay()
        Else
            showOverlay()
        End If
        Return True
    End If

    ' Down: dismiss overlay.
    If key = "down"
        If m.overlayVisible
            hideOverlay()
        Else If m.offerRestart
            m.video.seek = 0
            showToast("Starting from the beginning")
        End If
        Return True
    End If

    ' Left / Right: button navigation when overlay is visible; seek otherwise.
    If key = "left"
        If m.overlayVisible
            If m.ratingFocus > 0 Then m.ratingFocus = m.ratingFocus - 1
            updateRatingVisual()
            resetOverlayTimer()
        Else
            seekBy(-10)
        End If
        Return True
    End If

    If key = "right"
        If m.overlayVisible
            If m.ratingFocus < 2 Then m.ratingFocus = m.ratingFocus + 1
            updateRatingVisual()
            resetOverlayTimer()
        Else
            seekBy(30)
        End If
        Return True
    End If

    ' OK: toggle selected rating when overlay is up; pause/play otherwise.
    If key = "OK"
        If m.overlayVisible
            If m.ratingFocus = 0
                toggleRating(1)
            Else If m.ratingFocus = 1
                toggleRating(2)
            Else
                cycleSubtitle()
                resetOverlayTimer()
            End If
        Else
            togglePlayPause()
        End If
        Return True
    End If

    ' Play / Pause dedicated remote buttons.
    If key = "play"
        togglePlayPause()
        Return True
    End If

    ' Fast-forward / Rewind dedicated buttons.
    If key = "fwd"
        seekBy(30)
        Return True
    End If
    If key = "rev"
        seekBy(-10)
        Return True
    End If
    If key = "replay"
        seekBy(-20)
        Return True
    End If

    Return False
End Function

Sub togglePlayPause()
    If m.video.state = "playing"
        m.video.control = "pause"
    Else
        m.video.control = "play"
    End If
End Sub

Sub seekBy(deltaSecs As Integer)
    position = m.video.position
    If position = Invalid Then Return
    target = position + deltaSecs
    If target < 0 Then target = 0
    m.video.seek = target
    If m.overlayVisible Then updateOverlayPosition()
End Sub

Sub resetOverlayTimer()
    m.overlayTimer.control = "stop"
    m.overlayTimer.control = "start"
End Sub
