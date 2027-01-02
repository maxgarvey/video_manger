' components/Player.brs
'
' Lifecycle:
'   1.  videoData field is set by MainScene when the component is pushed.
'   2.  requestPlayback() asks the server how to play it; onPlaybackPlan() starts.
'   3.  The progress timer fires every 10 s to POST the current position.
'   4.  When playback finishes (state = "finished"), we POST /watched, which
'       also resets progress, then play the next episode or go back.
'   5.  If the user presses Back, we stop playback, POST the current position,
'       and fire navAction back.
'
' Key handling (Player Group holds focus, not the Video node):
'   Up          – toggle the info/rating overlay
'   Down        – dismiss the overlay; hidden: start over, while that is offered
'   Left/Right  – overlay visible: move between Like, Fav and Subtitles;
'                 hidden: seek −10 s / +30 s; presses add up, holding speeds up
'   OK          – overlay visible: use the selected button; hidden: pause/play,
'                 or jump there now while seeking, or play the next episode
'   Play        – pause/play (always)
'   Fwd / Rev   – seek ±30 s / ±10 s (always)
'   Replay      – seek −20 s (always)
'   *           – next subtitle track / off; autoplay on/off while the next
'                 episode is offered
'   Back        – call off a seek or the next episode; otherwise stop, save
'                 progress, navAction back
'   OK and Play try again while an error is shown.
'
' All HTTP calls use HttpTask so they run on a background thread and never
' block playback or the UI render thread.

Sub init()
    m.video         = m.top.FindNode("video")
    m.progressTimer = m.top.FindNode("progressTimer")
    m.overlayTimer  = m.top.FindNode("overlayTimer")
    m.tickTimer     = m.top.FindNode("tickTimer")
    m.holdTimer     = m.top.FindNode("holdTimer")
    m.commitTimer   = m.top.FindNode("commitTimer")
    m.seekBox       = m.top.FindNode("seekBox")
    m.seekTime      = m.top.FindNode("seekTime")
    m.seekNow       = m.top.FindNode("seekNow")
    m.seekMark      = m.top.FindNode("seekMark")
    m.nextCard      = m.top.FindNode("nextCard")
    m.nextThumb     = m.top.FindNode("nextThumb")
    m.nextWhen      = m.top.FindNode("nextWhen")
    m.nextTitle     = m.top.FindNode("nextTitle")
    m.nextHint      = m.top.FindNode("nextHint")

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
    m.lost          = False  ' the PC didn't answer; try again when it's back
    m.rechecked     = False  ' asked the PC again since playback last failed
    m.lastPosition  = 0      ' the video's own position is 0 after a failure
    m.failed        = False  ' playback failed; "finished" follows and means nothing
    m.stalled       = 0      ' seconds spent buffering without a break
    m.pingTask      = Invalid
    m.STALL_CHECK_EVERY = 15

    m.seekTarget    = -1     ' where a seek being made will land, -1 = none
    m.seekDelta     = 0
    m.seekRepeats   = 0
    m.heldKey       = ""
    m.sought        = -1     ' last seek, until playback has caught up with it

    m.upNext        = Invalid
    m.upNextTask    = Invalid
    m.nextDismissed = False
    m.askNext       = False  ' ended, waiting to hear if anyone is still there
    m.STILL_WATCHING_AFTER = 3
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
    m.tickTimer.ObserveField("fire", "onTick")
    m.holdTimer.ObserveField("fire", "onHoldTimer")
    m.commitTimer.ObserveField("fire", "commitSeek")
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
    m.planTask.timeout = 30    ' a disk may have to spin up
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
    m.forceConvert = False    ' the connection may have been all that was wrong
    If m.planTask.reached
        showRetry("Something went wrong on your PC.")
        Return
    End If
    showRetry("Can't reach your PC. Reconnecting…")
    m.lost = True
    m.top.navAction = {type: "lost"}
End Sub

Sub onNotice()
    If m.lost Then showRetry(m.top.notice)
End Sub

Sub onReload()
    If m.lost Then retry()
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

    m.failed = False
    m.stalled = 0
    m.video.content = content
    m.video.control = "play"
    applyTextSubtitle()
    updateRatingVisual()
    m.progressTimer.control = "start"
    m.tickTimer.control = "start"
    fetchUpNext()
End Sub

' Restart the stream from where the viewer is now.
Sub reloadAtCurrentPosition()
    notePosition()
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
    m.lost = False
    m.rechecked = False
    m.serverURL = m.top.serverURL    ' it may have been found elsewhere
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
    endSeek()
    m.nextCard.visible = False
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
    m.rechecked = False    ' it has been playing since
End Sub

Sub onTick()
    If m.video.position <> Invalid And m.video.position > 0 Then m.lastPosition = m.video.position
    If m.overlayVisible Then updateOverlayPosition()
    updateNextCard()
    watchForStall()
End Sub

' The Roku keeps trying a PC that has gone away for minutes before it reports an
' error, so ask the PC whether it is still there. Converting can be slow, so
' nothing is interrupted while it answers.
Sub watchForStall()
    If m.video.state <> "buffering"
        m.stalled = 0
        Return
    End If
    m.stalled = m.stalled + 1
    If m.stalled Mod m.STALL_CHECK_EVERY <> 0 Then Return
    m.pingTask = CreateObject("roSGNode", "HttpTask")
    m.pingTask.url = m.serverURL + "/info"
    m.pingTask.ObserveField("errMsg", "onPingError")
    m.pingTask.control = "RUN"
End Sub

Sub onPingError()
    If m.pingTask.reached Or m.stalled = 0 Or m.failed Or m.top.closing Then Return
    m.failed = True
    Print "Player: the PC stopped answering"
    endSeek()
    hideOverlay()
    m.nextCard.visible = False
    m.tickTimer.control = "stop"
    reloadAtCurrentPosition()
End Sub

' Makes the next stream start where this one got to.
Sub notePosition()
    If Not m.started Then Return
    If m.video.position <> Invalid And m.video.position > 0 Then m.lastPosition = m.video.position
    If m.lastPosition > 0 Then m.startPos = m.lastPosition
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
    m.tickTimer.control = "stop"
    endSeek()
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
        m.sought = -1
        hideMessage()
        If m.resumed
            m.resumed = False
            showToast("Resumed at " + formatDuration(m.startPos) + "  ·  Press Down to start over", 8)
            m.offerRestart = True
        End If
    End If

    If state = "finished" And Not m.failed
        m.progressTimer.control = "stop"
        m.tickTimer.control = "stop"
        endSeek()
        hideOverlay()
        m.video.globalCaptionMode = m.captionMode
        markWatched()
        onEpisodeEnd()

    Else If state = "error"
        m.failed = True
        Print "Player: error id="; m.videoID.ToStr(); " code="; m.video.errorCode; " "; m.video.errorMsg
        m.progressTimer.control = "stop"
        m.tickTimer.control = "stop"
        endSeek()
        hideOverlay()
        m.nextCard.visible = False
        notePosition()
        If m.mode = "direct" And Not m.forceConvert
            ' The Roku couldn't handle the original after all; convert it.
            m.forceConvert = True
            showMessage("Converting this video for your TV…")
            requestPlayback()
        Else If Not m.rechecked
            ' The PC may have gone away; asking it again finds out.
            m.rechecked = True
            showMessage("Loading…")
            requestPlayback()
        Else
            saveProgress()
            showRetry("This video couldn't be played.")
        End If
    End If
End Sub

' ── Key handling ─────────────────────────────────────────────────────────────

Function onKeyEvent(key As String, press As Boolean) As Boolean
    If Not press
        If key = m.heldKey Then releaseSeek()
        Return False
    End If
    m.top.unattended = 0

    ' Back calls off a seek or the next episode; otherwise it exits the player.
    If key = "back"
        If m.seekTarget >= 0
            endSeek()
            Return True
        End If
        If m.nextCard.visible
            m.nextDismissed = True
            m.nextCard.visible = False
            Return True
        End If
        closePlayer()
        m.top.navAction = {type: "back"}
        Return True
    End If

    If key = "OK" Or key = "play"
        If m.askNext
            playUpNext(0)
            Return True
        Else If m.canRetry
            retry()
            Return True
        Else If m.seekTarget >= 0
            commitSeek()
            Return True
        Else If key = "OK" And m.nextCard.visible
            markWatched()
            playUpNext(0)
            Return True
        End If
    End If

    ' * button: switch subtitles without opening the overlay.
    If key = "options"
        If m.nextCard.visible
            setAutoplay(Not autoplay())
            updateNextCard()
        Else
            cycleSubtitle()
        End If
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
            seekTo(0)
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
            startSeek(key, -10)
        End If
        Return True
    End If

    If key = "right"
        If m.overlayVisible
            If m.ratingFocus < 2 Then m.ratingFocus = m.ratingFocus + 1
            updateRatingVisual()
            resetOverlayTimer()
        Else
            startSeek(key, 30)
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
        startSeek(key, 30)
        Return True
    End If
    If key = "rev"
        startSeek(key, -10)
        Return True
    End If
    If key = "replay"
        If m.started
            endSeek()
            seekTo(seekableTime(currentTime() - 20))
        End If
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

' ── Seeking ───────────────────────────────────────────────────────────────────
'
' Presses move a target shown on screen. The video jumps there once, shortly
' after the last one, because each jump can mean converting from a new place.

Sub startSeek(key As String, delta As Integer)
    If Not m.started Or m.askNext Or m.messageBox.visible Then Return
    hideOverlay()
    m.nextCard.visible = False
    m.commitTimer.control = "stop"
    m.heldKey     = key
    m.seekDelta   = delta
    m.seekRepeats = 0
    moveTarget(delta)
    m.holdTimer.control = "start"
End Sub

Sub onHoldTimer()
    m.seekRepeats = m.seekRepeats + 1
    delta = m.seekDelta
    If m.seekRepeats > 24
        delta = delta * 6
    Else If m.seekRepeats > 8
        delta = delta * 3
    End If
    moveTarget(delta)
End Sub

Sub releaseSeek()
    m.heldKey = ""
    m.holdTimer.control = "stop"
    If m.seekTarget >= 0 Then m.commitTimer.control = "start"
End Sub

Sub moveTarget(delta As Integer)
    origin = m.seekTarget
    If origin < 0 Then origin = currentTime()
    m.seekTarget = seekableTime(origin + delta)

    m.seekTime.text = formatDuration(m.seekTarget)
    duration = m.video.duration
    If duration <> Invalid And duration > 0
        m.seekTime.text = m.seekTime.text + "  /  " + formatDuration(duration)
        m.seekMark.translation = [90 + Int(1734 * m.seekTarget / duration), 102]
        m.seekNow.width = Int(1740 * seekableTime(currentTime()) / duration)
    End If
    m.seekBox.visible = True
End Sub

Sub commitSeek()
    target = m.seekTarget
    endSeek()
    If target >= 0 Then seekTo(target)
End Sub

Sub endSeek()
    m.holdTimer.control = "stop"
    m.commitTimer.control = "stop"
    m.heldKey = ""
    m.seekTarget = -1
    m.seekBox.visible = False
End Sub

Sub seekTo(seconds As Float)
    m.sought = seconds
    m.video.seek = seconds
End Sub

' The position, or where the video is on its way to.
Function currentTime() As Float
    If m.sought >= 0 And m.video.state = "buffering" Then Return m.sought
    If m.video.position = Invalid Then Return 0
    Return m.video.position
End Function

' Keeps a time within the video, short of the very end.
Function seekableTime(seconds As Float) As Float
    duration = m.video.duration
    If duration <> Invalid And duration > 10 And seconds > duration - 5 Then seconds = duration - 5
    If seconds < 0 Then seconds = 0
    Return seconds
End Function

' ── The next episode ──────────────────────────────────────────────────────────

Sub fetchUpNext()
    If m.upNextTask <> Invalid Then Return
    If m.top.videoData.show = Invalid Or m.top.videoData.show = "" Then Return
    m.upNextTask = CreateObject("roSGNode", "HttpTask")
    m.upNextTask.url = m.serverURL + "/api/videos/" + m.videoID.ToStr() + "/next"
    m.upNextTask.ObserveField("result", "onUpNext")
    m.upNextTask.control = "RUN"
End Sub

Sub onUpNext()
    answer = ParseJSON(m.upNextTask.result)
    If Type(answer) <> "roAssociativeArray" Or answer.video = Invalid Then Return
    m.upNext = answer.video
    m.nextTitle.text = upNextName()
    If m.upNext.thumbnail_url <> Invalid Then m.nextThumb.uri = m.serverURL + m.upNext.thumbnail_url
End Sub

Function upNextName() As String
    name = m.upNext.episode_title
    If name = Invalid Or name = "" Then name = videoTitle(m.upNext)
    If m.upNext.episode <> Invalid And m.upNext.episode > 0 Then name = "E" + m.upNext.episode.ToStr() + "  " + name
    Return name
End Function

' Shown for the last 30 seconds.
Sub updateNextCard()
    If m.upNext = Invalid Or m.nextDismissed Or m.seekTarget >= 0 Or m.overlayVisible Or Not m.started Then Return
    duration = m.video.duration
    position = m.video.position
    If duration = Invalid Or position = Invalid Or duration < 120 Or position < duration - 30
        m.nextCard.visible = False
        Return
    End If
    If autoplay()
        remaining = Int(duration - position)
        If remaining < 0 Then remaining = 0
        m.nextWhen.text = "Up next in " + remaining.ToStr() + " s"
        m.nextHint.text = "OK  play now    BACK  cancel    *  turn autoplay off"
    Else
        m.nextWhen.text = "Up next"
        m.nextHint.text = "OK  play now    BACK  hide    *  turn autoplay on"
    End If
    m.nextCard.visible = True
End Sub

Sub onEpisodeEnd()
    m.nextCard.visible = False
    If m.upNext = Invalid Or m.nextDismissed Or Not autoplay()
        m.top.navAction = {type: "back"}
    Else If m.top.unattended >= m.STILL_WATCHING_AFTER
        showMessage("Still watching?" + Chr(10) + "Press OK to play " + upNextName() + ", or Back to leave.")
        m.askNext = True
    Else
        playUpNext(m.top.unattended + 1)
    End If
End Sub

Sub playUpNext(unattended As Integer)
    m.started = False    ' this one is done; don't save a position for it
    m.top.navAction = {type: "playNext", videoData: m.upNext, unattended: unattended}
End Sub

Sub markWatched()
    If m.videoID = Invalid Or m.serverURL = "" Then Return
    postAsync(m.serverURL + "/videos/" + m.videoID.ToStr() + "/watched", "")
End Sub

Function autoplay() As Boolean
    section = CreateObject("roRegistrySection", "VideoManger")
    Return Not section.Exists("autoplay") Or section.Read("autoplay") <> "off"
End Function

Sub setAutoplay(enabled As Boolean)
    section = CreateObject("roRegistrySection", "VideoManger")
    value = "off"
    If enabled Then value = "on"
    section.Write("autoplay", value)
    section.Flush()
End Sub

Sub resetOverlayTimer()
    m.overlayTimer.control = "stop"
    m.overlayTimer.control = "start"
End Sub
