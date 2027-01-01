/* player.js — the players opened in tabs of the main page.
 *
 * Loaded once by index.html. player.html calls initPlayer for each video; the
 * other functions are globals, used by onclick and similar attributes there.
 */

// Sets up the player for video id, a number, once its HTML is in the page.
function initPlayer(id) {
  initOverlay(id);
  initProgress(id);
  restoreVideoFilter(id);
  restoreAudio(id);
  renderCustomColorPresets(id);
  renderCustomAudioPresets(id);
  initAutoAdvance(id);
}

// Shows the controls while the mouse moves.
function initOverlay(id) {
  var pane = document.getElementById('vid-' + id) &&
             document.getElementById('vid-' + id).closest('.tab-pane');
  if (!pane) return;
  var hideTimer = null;
  function showOverlay() {
    pane.classList.add('overlay-show');
    clearTimeout(hideTimer);
    hideTimer = setTimeout(function() { pane.classList.remove('overlay-show'); }, 2000);
  }
  function hideOverlay() {
    clearTimeout(hideTimer);
    pane.classList.remove('overlay-show');
  }
  pane.addEventListener('mousemove', showOverlay);
  pane.addEventListener('mouseleave', hideOverlay);
}

// Resumes where the video was left, and keeps saving the position.
function initProgress(id) {
  var vid = document.getElementById('vid-' + id);
  function enqueueProgress() {
    if (vid.currentTime < 1) return;
    progressBatcher.enqueue(id, vid.currentTime);
  }
  fetch('/videos/' + id + '/progress')
    .then(function(r){ return r.json(); })
    .then(function(d){
      if (d.position > 1) {
        vid.addEventListener('loadedmetadata', function() {
          // Finished last time (finishedAtShare in home.go): start over.
          var pos = (vid.duration && d.position >= vid.duration * 0.95) ? 0 : d.position;
          if (pos > 0) vid.currentTime = pos;
        }, { once: true });
      }
    });
  vid.addEventListener('pause', enqueueProgress);
  vid.addEventListener('play', function() {
    vid._progressTimer = setInterval(enqueueProgress, 5000);
  });
  vid.addEventListener('pause', function() {
    clearInterval(vid._progressTimer);
  });
}

function restoreVideoFilter(id) {
  try {
    var stored = JSON.parse(localStorage.getItem('vf-'+id) || 'null');
    if (!stored) return;
    var map = {brightness:stored.b,contrast:stored.c,saturate:stored.s,hue:stored.h,sepia:stored.p};
    var labels = {brightness:'%',contrast:'%',saturate:'%',hue:'°',sepia:'%'};
    Object.keys(map).forEach(function(k){
      var el = document.getElementById('cc-'+k+'-'+id); if (el) el.value = map[k];
      var lb = document.getElementById('ccv-'+k+'-'+id); if (lb) lb.textContent = map[k]+labels[k];
    });
    applyVideoFilter(id);
  } catch(e){}
}

function restoreAudio(id) {
  // Restore persisted settings into sliders (audio init stays lazy until first play/interaction)
  (function restore() {
    try {
      var stored = JSON.parse(localStorage.getItem('va-' + id) || 'null');
      if (!stored) return;
      ['vol','pan','comp','bass','lmid','mid','hmid','treble'].forEach(function(k) {
        if (stored[k] == null) return;
        var el = document.getElementById('ac-' + k + '-' + id);
        if (el) el.value = stored[k];
        var lb = document.getElementById('acv-' + k + '-' + id);
        if (!lb) return;
        if (k==='vol') lb.textContent = stored[k] + '%';
        else if (k==='pan') lb.textContent = stored[k];
        else if (k==='comp') lb.textContent = stored[k] + '×';
        else lb.textContent = window.fmtDb(stored[k]);
      });
      // Show the button as "active" if any non-default setting is stored
      var nonDefault = Object.keys(stored).some(function(k) {
        return parseFloat(stored[k]) !== ({vol:100,pan:0,comp:1,bass:0,lmid:0,mid:0,hmid:0,treble:0}[k]);
      });
      if (nonDefault) document.getElementById('audio-btn-' + id).style.opacity = '1';
    } catch(e) {}
  })();

  // Apply saved audio settings on first play (AudioContext requires user gesture)
  document.getElementById('vid-' + id).addEventListener('play', function() {
    try {
      if (localStorage.getItem('va-' + id)) window.applyAudio(id);
    } catch(e) {}
  }, {once: true});
}

// Marks the video watched at its end and goes on to the next one in the folder.
function initAutoAdvance(id) {
  var vid = document.getElementById('vid-' + id);
  if (!vid) return;
  vid.addEventListener('ended', function() {
    if (vid.loop) return;
    // Progress alone can't tell when the library doesn't know the length.
    fetch('/videos/' + id + '/watched', {method: 'POST'});
    // Find this video's row in the sidebar.
    var li = document.querySelector('li[data-video-id="' + id + '"]');
    if (!li) return;
    // Find the folder group (<details> containing this video).
    var details = li.closest('details');
    var cb = details && details.querySelector('.rand-dir-cb');
    var group = cb && cb.dataset.group;
    if (!group) return;
    if (typeof getFolderPrefs !== 'function') return;
    var prefs = getFolderPrefs(group);
    if (!prefs.autoAdvance) return;
    // Collect all video rows in this group.
    var items = Array.from(details.querySelectorAll('li[data-video-id]'));
    if (items.length === 0) return;
    var nextLi;
    if (prefs.shuffle) {
      var others = items.filter(function(x) { return parseInt(x.dataset.videoId) !== id; });
      var pool = others.length ? others : items;
      nextLi = pool[Math.floor(Math.random() * pool.length)];
    } else {
      var idx = items.findIndex(function(x) { return parseInt(x.dataset.videoId) === id; });
      nextLi = items[(idx + 1) % items.length];
    }
    var btn = nextLi && nextLi.querySelector('button[data-id]');
    if (btn && typeof openTab === 'function') openTab(parseInt(btn.dataset.id), btn.dataset.title);
  });
}

// ── Color filter ───────────────────────────────────────────────────────
function applyVideoFilter(id) {
  var w = document.getElementById('vid-wrap-'+id);
  if (!w) return;
  var b = document.getElementById('cc-brightness-'+id).value;
  var c = document.getElementById('cc-contrast-'+id).value;
  var s = document.getElementById('cc-saturate-'+id).value;
  var h = document.getElementById('cc-hue-'+id).value;
  var p = document.getElementById('cc-sepia-'+id).value;
  w.style.filter = 'brightness('+b+'%) contrast('+c+'%) saturate('+s+'%) hue-rotate('+h+'deg) sepia('+p+'%)';
  try { localStorage.setItem('vf-'+id, JSON.stringify({b:b,c:c,s:s,h:h,p:p})); } catch(e){}
}
function resetVideoFilter(id) {
  ['brightness','contrast','saturate','hue','sepia'].forEach(function(k,i){
    var el = document.getElementById('cc-'+k+'-'+id);
    if (el) el.value = [100,100,100,0,0][i];
  });
  ['brightness','contrast','saturate'].forEach(function(k){ document.getElementById('ccv-'+k+'-'+id).textContent='100%'; });
  document.getElementById('ccv-hue-'+id).textContent='0°';
  document.getElementById('ccv-sepia-'+id).textContent='0%';
  var w = document.getElementById('vid-wrap-'+id);
  if (w) w.style.filter = '';
  try { localStorage.removeItem('vf-'+id); } catch(e){}
}
// ── Audio processing (Web Audio API) ────────────────────────────────────
(function () {
  // Shared node registry across all open tabs.
  if (!window._audioNodes) window._audioNodes = {};

  // Format a dB value: "+3.0dB" / "-2.5dB" / "0dB"
  window.fmtDb = function(v) {
    var n = parseFloat(v);
    if (n === 0) return '0dB';
    return (n > 0 ? '+' : '') + n.toFixed(1) + 'dB';
  };

  function initNodes(vid_id) {
    if (window._audioNodes[vid_id]) return window._audioNodes[vid_id];
    var el = document.getElementById('vid-' + vid_id);
    if (!el) return null;
    try {
      var ctx = new (window.AudioContext || window.webkitAudioContext)();
      var gain = ctx.createGain();
      // 5-band EQ: low shelf → peaking × 3 → high shelf
      var eqSpecs = [
        {type:'lowshelf',  freq:80},
        {type:'peaking',   freq:300,  Q:1.0},
        {type:'peaking',   freq:1000, Q:1.0},
        {type:'peaking',   freq:4000, Q:1.0},
        {type:'highshelf', freq:12000},
      ];
      var bands = eqSpecs.map(function(s) {
        var f = ctx.createBiquadFilter();
        f.type = s.type;
        f.frequency.value = s.freq;
        if (s.Q) f.Q.value = s.Q;
        f.gain.value = 0;
        return f;
      });
      var comp = ctx.createDynamicsCompressor();
      comp.knee.value = 30; comp.attack.value = 0.003; comp.release.value = 0.25;
      comp.ratio.value = 1; comp.threshold.value = 0;
      var panner = ctx.createStereoPanner ? ctx.createStereoPanner() : null;

      // Chain: src → gain → eq[0..4] → comp → [panner] → out
      var chain = [gain].concat(bands).concat([comp]);
      if (panner) chain.push(panner);
      for (var i = 0; i < chain.length - 1; i++) chain[i].connect(chain[i+1]);
      chain[chain.length - 1].connect(ctx.destination);
      ctx.createMediaElementSource(el).connect(chain[0]);

      var nodes = {ctx:ctx, gain:gain, bands:bands, comp:comp, panner:panner};
      window._audioNodes[vid_id] = nodes;
      return nodes;
    } catch(e) { return null; }
  }

  window.applyAudio = function(vid_id) {
    var n = initNodes(vid_id);
    if (!n) return;
    if (n.ctx.state === 'suspended') n.ctx.resume();
    n.gain.gain.value = document.getElementById('ac-vol-' + vid_id).value / 100;
    ['bass','lmid','mid','hmid','treble'].forEach(function(k, i) {
      n.bands[i].gain.value = parseFloat(document.getElementById('ac-' + k + '-' + vid_id).value);
    });
    var ratio = parseFloat(document.getElementById('ac-comp-' + vid_id).value);
    n.comp.ratio.value = ratio;
    n.comp.threshold.value = ratio > 1 ? -24 : 0;
    if (n.panner) n.panner.pan.value = document.getElementById('ac-pan-' + vid_id).value / 100;
    // Persist to localStorage
    try {
      var state = {};
      ['vol','pan','comp','bass','lmid','mid','hmid','treble'].forEach(function(k) {
        var el = document.getElementById('ac-' + k + '-' + vid_id);
        if (el) state[k] = el.value;
      });
      localStorage.setItem('va-' + vid_id, JSON.stringify(state));
    } catch(e) {}
  };

  window.resetAudio = function(vid_id) {
    var defs = {vol:100, pan:0, comp:1, bass:0, lmid:0, mid:0, hmid:0, treble:0};
    Object.keys(defs).forEach(function(k) {
      var el = document.getElementById('ac-' + k + '-' + vid_id);
      if (el) el.value = defs[k];
    });
    ['vol','pan','comp','bass','lmid','mid','hmid','treble'].forEach(function(k) {
      var lb = document.getElementById('acv-' + k + '-' + vid_id);
      if (!lb) return;
      if (k==='vol') lb.textContent='100%';
      else if (k==='pan') lb.textContent='0';
      else if (k==='comp') lb.textContent='1×';
      else lb.textContent='0dB';
    });
    window.applyAudio(vid_id);
    try { localStorage.removeItem('va-' + vid_id); } catch(e) {}
  };
})();

// ── Trim strip ─────────────────────────────────────────────────────────
var TRIM_STEPS = 1000;

function trimParseSecs(v) {
  v = (v||'').trim(); if (!v) return NaN;
  var p = v.split(':');
  if (p.length===3) return (+p[0])*3600+(+p[1])*60+(+p[2]);
  if (p.length===2) return (+p[0])*60+(+p[1]);
  return +p[0];
}
function trimFmt(s) {
  s = Math.round(s); var m=Math.floor(s/60), sc=s%60;
  return m+':'+(sc<10?'0':'')+sc;
}
function trimDur(id) {
  var v = document.getElementById('vid-'+id);
  return (v && isFinite(v.duration) && v.duration>0) ? v.duration : 0;
}
function trimUpdateBar(id, startSec, endSec) {
  var dur = trimDur(id); if (dur<=0) return;
  var s = Math.max(0, Math.min(startSec/dur, 1));
  var e = Math.max(0, Math.min(endSec/dur, 1));
  document.getElementById('trim-region-'+id).style.left  = (s*100)+'%';
  document.getElementById('trim-region-'+id).style.right = ((1-e)*100)+'%';
  document.getElementById('trim-ts-'+id).style.left = (s*100)+'%';
  document.getElementById('trim-te-'+id).style.left = (e*100)+'%';
  document.getElementById('trim-rs-'+id).value = Math.round(s*TRIM_STEPS);
  document.getElementById('trim-re-'+id).value = Math.round(e*TRIM_STEPS);
}
function trimDoSubmit(id, keepOriginal) {
  document.getElementById('keep-original-'+id).value = keepOriginal;
  document.getElementById('trim-confirm-'+id).style.display = 'none';
  document.getElementById('trim-form-'+id).requestSubmit();
}

// ── Edit sub-bar toggle ───────────────────────────────────────────────────
function toggleEditSub(id) {
  var sub = document.getElementById('edit-sub-'+id);
  var btn = document.getElementById('edit-btn-'+id);
  var opening = sub.style.display !== 'flex';
  sub.style.display = opening ? 'flex' : 'none';
  btn.style.opacity = opening ? '1' : '0.5';
  if (!opening) {
    // Collapse any open edit panels when closing the sub-bar
    var ts = document.getElementById('trim-strip-'+id);
    if (ts && ts.style.display === 'flex') { ts.style.display = 'none'; document.getElementById('trim-btn-'+id).style.opacity = '0.5'; }
    var ds = document.getElementById('delogo-strip-'+id);
    var dl = document.getElementById('delogo-overlay-'+id);
    if (ds && ds.style.display === 'flex') { ds.style.display = 'none'; if (dl) dl.style.display = 'none'; document.getElementById('delogo-btn-'+id).style.opacity = '0.5'; }
    var cb = document.getElementById('color-bar-'+id);
    if (cb && cb.style.display !== 'none') { cb.style.display = 'none'; document.getElementById('color-btn-'+id).style.opacity = '0.5'; }
    var ab = document.getElementById('audio-bar-'+id);
    if (ab && ab.style.display !== 'none') { ab.style.display = 'none'; document.getElementById('audio-btn-'+id).style.opacity = '0.5'; }
  }
}

// ── Delogo helpers ────────────────────────────────────────────────────────
function toggleDelogoStrip(id) {
  var strip   = document.getElementById('delogo-strip-'+id);
  var overlay = document.getElementById('delogo-overlay-'+id);
  var btn     = document.getElementById('delogo-btn-'+id);
  if (strip.style.display === 'flex') {
    strip.style.display   = 'none';
    overlay.style.display = 'none';
    btn.style.opacity     = '0.5';
  } else {
    strip.style.display   = 'flex';
    overlay.style.display = 'block';
    btn.style.opacity     = '1';
    delogoTempUpdate(id); // initialise swatch
  }
}

// Convert colour temperature (K) to an approximate RGB hex (Tanner Helland method).
function delogoTempToHex(K) {
  var t = K / 100;
  var r, g, b;
  if (t <= 66) {
    r = 255;
    g = t <= 0 ? 0 : Math.min(255, 99.4708025861 * Math.log(t) - 161.1195681661);
  } else {
    r = Math.min(255, 329.698727447 * Math.pow(t - 60, -0.1332047592));
    g = Math.min(255, 288.1221695283 * Math.pow(t - 60, -0.0755148492));
  }
  b = t >= 66 ? 255 : (t <= 19 ? 0 : Math.min(255, 138.5177312231 * Math.log(t - 10) - 305.0447927307));
  r = Math.max(0, Math.round(r));
  g = Math.max(0, Math.round(g));
  b = Math.max(0, Math.round(b));
  return '#' + [r,g,b].map(function(v){ return v.toString(16).padStart(2,'0'); }).join('');
}

function delogoTempUpdate(id) {
  var K   = +document.getElementById('delogo-temp-'+id).value;
  var hex = delogoTempToHex(K);
  document.getElementById('delogo-swatch-'+id).style.background = hex;
  document.getElementById('delogo-temp-label-'+id).textContent  = K + ' K';
  // Convert '#RRGGBB' → '0xRRGGBB' for ffmpeg
  document.getElementById('delogo-color-'+id).value = '0x' + hex.slice(1).toUpperCase();
}

// Returns the content rect of the video within its element (accounts for object-fit:contain).
function delogoVideoRect(id) {
  var v  = document.getElementById('vid-'+id);
  var vw = v.videoWidth  || v.clientWidth;
  var vh = v.videoHeight || v.clientHeight;
  var dw = v.clientWidth;
  var dh = v.clientHeight;
  var scale = Math.min(dw / vw, dh / vh);
  return { x: (dw - vw*scale)/2, y: (dh - vh*scale)/2, scale: scale };
}

var _delogoDrag = {}; // keyed by video id
function delogoDown(e, id) {
  var ol = document.getElementById('delogo-overlay-'+id);
  var rect = ol.getBoundingClientRect();
  _delogoDrag[id] = { sx: e.clientX - rect.left, sy: e.clientY - rect.top, active: true };
  var sel = document.getElementById('delogo-sel-'+id);
  sel.style.display = 'block';
  sel.style.left  = _delogoDrag[id].sx + 'px';
  sel.style.top   = _delogoDrag[id].sy + 'px';
  sel.style.width = '0px'; sel.style.height = '0px';
  e.preventDefault();
}
function delogoMove(e, id) {
  if (!(_delogoDrag[id] && _delogoDrag[id].active)) return;
  var ol   = document.getElementById('delogo-overlay-'+id);
  var rect = ol.getBoundingClientRect();
  var cx   = e.clientX - rect.left;
  var cy   = e.clientY - rect.top;
  var sx   = _delogoDrag[id].sx, sy = _delogoDrag[id].sy;
  var sel  = document.getElementById('delogo-sel-'+id);
  sel.style.left   = Math.min(sx,cx)+'px';
  sel.style.top    = Math.min(sy,cy)+'px';
  sel.style.width  = Math.abs(cx-sx)+'px';
  sel.style.height = Math.abs(cy-sy)+'px';
  e.preventDefault();
}
function delogoUp(e, id) {
  if (!(_delogoDrag[id] && _delogoDrag[id].active)) return;
  _delogoDrag[id].active = false;
  var ol   = document.getElementById('delogo-overlay-'+id);
  var rect = ol.getBoundingClientRect();
  var cx   = e.clientX - rect.left;
  var cy   = e.clientY - rect.top;
  var sx   = _delogoDrag[id].sx, sy = _delogoDrag[id].sy;
  var vr   = delogoVideoRect(id);
  // Convert overlay coords → video pixel coords
  function toVidPx(v) { return Math.max(0, Math.round((v - vr.x) / vr.scale)); }
  var px = toVidPx(Math.min(sx,cx));
  var py = toVidPx(Math.min(sy,cy));
  var pw = Math.round(Math.abs(cx-sx) / vr.scale);
  var ph = Math.round(Math.abs(cy-sy) / vr.scale);
  document.getElementById('delogo-x-'+id).value = px;
  document.getElementById('delogo-y-'+id).value = py;
  document.getElementById('delogo-w-'+id).value = pw;
  document.getElementById('delogo-h-'+id).value = ph;
  document.getElementById('delogo-coords-'+id).textContent =
    'x='+px+' y='+py+' w='+pw+' h='+ph;
}
function delogoSubmitClick(id) {
  if (+document.getElementById('delogo-w-'+id).value === 0) {
    alert('Please drag a region on the video first.');
    return;
  }
  document.getElementById('delogo-confirm-'+id).style.display = 'flex';
}
function delogoDoSubmit(id, keepOriginal) {
  document.getElementById('delogo-keep-'+id).value = keepOriginal;
  document.getElementById('delogo-confirm-'+id).style.display = 'none';
  document.getElementById('delogo-form-'+id).requestSubmit();
}
function trimRangeInput(id) {
  var dur = trimDur(id); if (dur<=0) return;
  var rs = +document.getElementById('trim-rs-'+id).value;
  var re = +document.getElementById('trim-re-'+id).value;
  if (rs >= re) { rs = re-1; document.getElementById('trim-rs-'+id).value = rs; }
  var startSec = (rs/TRIM_STEPS)*dur, endSec = (re/TRIM_STEPS)*dur;
  document.getElementById('trim-start-'+id).value = trimFmt(startSec);
  document.getElementById('trim-end-'+id).value   = trimFmt(endSec);
  trimUpdateBar(id, startSec, endSec);
  var active = document.activeElement && document.activeElement.id;
  var vid = document.getElementById('vid-'+id);
  if (vid) vid.currentTime = (active==='trim-re-'+id) ? endSec : startSec;
}
function trimTextInput(id, which) {
  var dur = trimDur(id);
  var startSec = trimParseSecs(document.getElementById('trim-start-'+id).value);
  var endSec   = trimParseSecs(document.getElementById('trim-end-'+id).value);
  if (isNaN(startSec)) startSec = 0;
  if (isNaN(endSec))   endSec   = dur;
  trimUpdateBar(id, startSec, endSec);
  var vid = document.getElementById('vid-'+id);
  if (vid) vid.currentTime = (which==='end') ? endSec : startSec;
}
function openTrimStrip(id) {
  var strip = document.getElementById('trim-strip-'+id);
  strip.style.display = 'flex';
  var vid = document.getElementById('vid-'+id);
  if (!vid) return;
  // Auto-set start/end based on playback state (items #2 and #9)
  if (!vid.paused) {
    vid.pause();
    document.getElementById('trim-start-'+id).value = Math.floor(vid.currentTime);
  } else if (vid.duration > 0 && vid.currentTime / vid.duration > 0.7) {
    document.getElementById('trim-end-'+id).value = Math.floor(vid.currentTime);
  }
  // Sync bar — init once metadata is available
  function doInit() {
    var dur = trimDur(id); if (dur <= 0) return;
    var startSec = trimParseSecs(document.getElementById('trim-start-'+id).value) || 0;
    var endEl = document.getElementById('trim-end-'+id);
    var endSec = endEl.value ? trimParseSecs(endEl.value) : dur;
    if (isNaN(endSec)) endSec = dur;
    trimUpdateBar(id, startSec, endSec);
  }
  if (vid.readyState >= 1 && isFinite(vid.duration)) { doInit(); }
  else { vid.addEventListener('loadedmetadata', doInit, {once:true}); }
}

// ── Floating widgets (Color / Audio) ────────────────────────────────────────

// Toggle a floating widget open/closed; position centered over the video on first open.
function toggleFloatWidget(widgetId, btnId, triggerEl) {
  var w   = document.getElementById(widgetId);
  var btn = document.getElementById(btnId);
  if (!w) return;
  var opening = w.style.display === 'none';
  w.style.display = opening ? 'block' : 'none';
  if (btn) btn.style.opacity = opening ? '1' : '0.5';
  if (opening && !w._positioned) {
    w._positioned = true;
    var numId = widgetId.replace(/^(color|audio)-bar-/, '');
    var vidEl = document.getElementById('vid-' + numId);
    if (vidEl) {
      var vr = vidEl.getBoundingClientRect();
      var ww = parseInt(w.style.width) || 380;
      w.style.left = Math.max(4, vr.left + (vr.width - ww) / 2) + 'px';
      w.style.top  = Math.max(4, vr.top + 16) + 'px';
    } else {
      w.style.left = '40px';
      w.style.top  = '80px';
    }
  }
}

// ── Color presets ────────────────────────────────────────────────────────────
var COLOR_PRESETS = {
  'normal':  {b:100, c:100, s:100, h:0,   p:0},
  'vivid':   {b:105, c:120, s:150, h:0,   p:0},
  'muted':   {b:95,  c:90,  s:60,  h:0,   p:0},
  'warm':    {b:105, c:105, s:110, h:15,  p:20},
  'cool':    {b:100, c:105, s:95,  h:200, p:0},
  'film':    {b:95,  c:110, s:85,  h:5,   p:15},
  'vhs':     {b:90,  c:130, s:120, h:10,  p:25},
  'noir':    {b:100, c:130, s:0,   h:0,   p:0},
  'fade':    {b:115, c:80,  s:75,  h:0,   p:10},
  'chrome':  {b:105, c:120, s:130, h:350, p:5},
};
function applyColorPreset(id, name) {
  var p = COLOR_PRESETS[name]; if (!p) return;
  var fields = {brightness:p.b, contrast:p.c, saturate:p.s, hue:p.h, sepia:p.p};
  var units = {brightness:'%', contrast:'%', saturate:'%', hue:'°', sepia:'%'};
  Object.keys(fields).forEach(function(k) {
    var el = document.getElementById('cc-'+k+'-'+id); if (el) el.value = fields[k];
    var lb = document.getElementById('ccv-'+k+'-'+id); if (lb) lb.textContent = fields[k]+units[k];
  });
  applyVideoFilter(id);
}

// ── Audio presets ────────────────────────────────────────────────────────────
var AUDIO_PRESETS = {
  'flat':           {vol:100, pan:0,  comp:1,  bass:0,   lmid:0,   mid:0,  hmid:0,  treble:0},
  'small-speakers': {vol:100, pan:0,  comp:3,  bass:-4,  lmid:0,   mid:3,  hmid:4,  treble:4},
  'bass-boost':     {vol:100, pan:0,  comp:1,  bass:8,   lmid:2,   mid:0,  hmid:-1, treble:0},
  'super-bass':     {vol:100, pan:0,  comp:4,  bass:12,  lmid:4,   mid:-2, hmid:-2, treble:0},
  'classical':      {vol:100, pan:0,  comp:1,  bass:2,   lmid:0,   mid:0,  hmid:2,  treble:4},
  'vocal':          {vol:100, pan:0,  comp:4,  bass:-2,  lmid:0,   mid:4,  hmid:4,  treble:2},
  'podcast':        {vol:100, pan:0,  comp:6,  bass:-3,  lmid:0,   mid:5,  hmid:3,  treble:2},
  'late-night':     {vol:120, pan:0,  comp:8,  bass:4,   lmid:0,   mid:3,  hmid:2,  treble:0},
  'cinematic':      {vol:100, pan:0,  comp:3,  bass:6,   lmid:0,   mid:-2, hmid:2,  treble:4},
};
function applyAudioPreset(id, name, customData) {
  var p = customData || AUDIO_PRESETS[name]; if (!p) return;
  var defs = {vol:100, pan:0, comp:1, bass:0, lmid:0, mid:0, hmid:0, treble:0};
  Object.keys(p).forEach(function(k) {
    var el = document.getElementById('ac-'+k+'-'+id); if (el) el.value = p[k];
    var lb = document.getElementById('acv-'+k+'-'+id); if (!lb) return;
    if (k==='vol')  lb.textContent = p[k]+'%';
    else if (k==='pan')  lb.textContent = p[k];
    else if (k==='comp') lb.textContent = p[k]+'×';
    else lb.textContent = window.fmtDb(p[k]);
  });
  window.applyAudio(id);
}

// ── Custom preset save / render / delete ─────────────────────────────────────

// Color
function saveCustomColorPreset(id) {
  var name = prompt('Name for this color preset:');
  if (!name) return;
  name = name.trim();
  if (!name) return;
  var p = {};
  ['brightness','contrast','saturate','hue','sepia'].forEach(function(k) {
    var el = document.getElementById('cc-'+k+'-'+id); if (el) p[k] = el.value;
  });
  try {
    var all = JSON.parse(localStorage.getItem('vf-custom') || '{}');
    all[name] = p;
    localStorage.setItem('vf-custom', JSON.stringify(all));
  } catch(e) {}
  renderCustomColorPresets(id);
}
function deleteCustomColorPreset(name, id) {
  try {
    var all = JSON.parse(localStorage.getItem('vf-custom') || '{}');
    delete all[name];
    localStorage.setItem('vf-custom', JSON.stringify(all));
  } catch(e) {}
  renderCustomColorPresets(id);
}
function renderCustomColorPresets(id) {
  var container = document.getElementById('cc-custom-'+id);
  if (!container) return;
  container.innerHTML = '';
  try {
    var all = JSON.parse(localStorage.getItem('vf-custom') || '{}');
    Object.keys(all).forEach(function(name) {
      var p = all[name];
      var chip = document.createElement('span');
      chip.className = 'preset-chip preset-chip-saved';
      var applyBtn = document.createElement('button');
      applyBtn.className = 'preset-chip-label';
      applyBtn.textContent = name;
      applyBtn.onclick = function() {
        var units = {brightness:'%', contrast:'%', saturate:'%', hue:'°', sepia:'%'};
        Object.keys(p).forEach(function(k) {
          var el = document.getElementById('cc-'+k+'-'+id); if (el) el.value = p[k];
          var lb = document.getElementById('ccv-'+k+'-'+id); if (lb) lb.textContent = p[k]+units[k];
        });
        applyVideoFilter(id);
      };
      var delBtn = document.createElement('button');
      delBtn.className = 'preset-chip-del';
      delBtn.textContent = '×';
      delBtn.title = 'Delete preset';
      delBtn.onclick = function(e) { e.stopPropagation(); deleteCustomColorPreset(name, id); };
      chip.appendChild(applyBtn);
      chip.appendChild(delBtn);
      container.appendChild(chip);
    });
  } catch(e) {}
}

// Audio
function saveCustomAudioPreset(id) {
  var name = prompt('Name for this audio preset:');
  if (!name) return;
  name = name.trim();
  if (!name) return;
  var p = {};
  ['vol','pan','comp','bass','lmid','mid','hmid','treble'].forEach(function(k) {
    var el = document.getElementById('ac-'+k+'-'+id); if (el) p[k] = el.value;
  });
  try {
    var all = JSON.parse(localStorage.getItem('va-custom') || '{}');
    all[name] = p;
    localStorage.setItem('va-custom', JSON.stringify(all));
  } catch(e) {}
  renderCustomAudioPresets(id);
}
function deleteCustomAudioPreset(name, id) {
  try {
    var all = JSON.parse(localStorage.getItem('va-custom') || '{}');
    delete all[name];
    localStorage.setItem('va-custom', JSON.stringify(all));
  } catch(e) {}
  renderCustomAudioPresets(id);
}
function renderCustomAudioPresets(id) {
  var container = document.getElementById('ac-custom-'+id);
  if (!container) return;
  container.innerHTML = '';
  try {
    var all = JSON.parse(localStorage.getItem('va-custom') || '{}');
    Object.keys(all).forEach(function(name) {
      var p = all[name];
      var chip = document.createElement('span');
      chip.className = 'preset-chip preset-chip-saved';
      var applyBtn = document.createElement('button');
      applyBtn.className = 'preset-chip-label';
      applyBtn.textContent = name;
      applyBtn.onclick = function() { applyAudioPreset(id, '__custom__' + name, p); };
      var delBtn = document.createElement('button');
      delBtn.className = 'preset-chip-del';
      delBtn.textContent = '×';
      delBtn.title = 'Delete preset';
      delBtn.onclick = function(e) { e.stopPropagation(); deleteCustomAudioPreset(name, id); };
      chip.appendChild(applyBtn);
      chip.appendChild(delBtn);
      container.appendChild(chip);
    });
  } catch(e) {}
}

// Drag-to-move: called on mousedown on the title bar.
function floatWidgetDragStart(e, el) {
  if (e.button !== 0) return;
  e.preventDefault();
  var startX = e.clientX - el.offsetLeft;
  var startY = e.clientY - el.offsetTop;
  function onMove(e) {
    el.style.left = (e.clientX - startX) + 'px';
    el.style.top  = (e.clientY - startY) + 'px';
  }
  function onUp() {
    document.removeEventListener('mousemove', onMove);
    document.removeEventListener('mouseup',   onUp);
  }
  document.addEventListener('mousemove', onMove);
  document.addEventListener('mouseup',   onUp);
}

// ── Convert panel ───────────────────────────────────────────────────────────
function convUpdateQuality(vid) {
  var fmt = document.querySelector('input[name="conv-format-' + vid + '"]:checked');
  var row = document.getElementById('conv-quality-' + vid);
  if (fmt && row) {
    var isMkv = fmt.value === 'mkv-copy';
    row.style.display = isMkv ? 'none' : '';
    row.querySelectorAll('input[type="radio"]').forEach(function(el) {
      el.disabled = isMkv;
    });
  }
}

function startConvert(vid) {
  var fmtEl = document.querySelector('input[name="conv-format-' + vid + '"]:checked');
  var qEl   = document.querySelector('input[name="conv-quality-' + vid + '"]:checked');
  var format  = fmtEl ? fmtEl.value : 'mp4-h264';
  var quality = qEl   ? qEl.value   : 'balanced';
  var out = document.getElementById('convert-output-' + vid);
  out.innerHTML = '<span style="color:#888;font-size:0.78rem"><span class="spinner"></span> Starting…</span>';
  var fd = new FormData();
  fd.append('format', format);
  fd.append('quality', quality);
  fetch('/videos/' + vid + '/convert', {method: 'POST', body: fd})
    .then(function(r) { return r.text(); })
    .then(function(html) {
      // Unlike innerHTML, this runs the script that follows the progress.
      htmx.swap(out, html, {swapStyle: 'innerHTML'});
    })
    .catch(function(e) {
      out.innerHTML = '<span style="color:#f08080;font-size:0.78rem">✗ ' + e + '</span>';
    });
}
