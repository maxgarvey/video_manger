/* app.js — the main page: panels, tabs, library list and shortcuts.
 *
 * A classic script, like the others here: its functions are globals, used by
 * onclick and similar attributes in the templates.
 */

// ── Panel helpers (mutually exclusive) ─────────────────────────
function closeAllPanels() {
  document.body.classList.remove('lib-open', 'cfg-open');
  document.body.classList.add('info-collapsed');
}

function toggleLib() {
  var opening = !document.body.classList.contains('lib-open');
  closeAllPanels();
  if (opening) {
    document.body.classList.add('lib-open');
    progressBatcher.flush();
    setTimeout(refreshShelves, 300);
    setTimeout(function() { document.getElementById('video-search').focus(); }, 50);
  }
}

function toggleCfg() {
  var opening = !document.body.classList.contains('cfg-open');
  closeAllPanels();
  if (opening) {
    document.body.classList.add('cfg-open');
    setTimeout(function() {
      var el = document.querySelector('#settings-panel input, #settings-panel select, #settings-panel button');
      if (el) el.focus();
    }, 260);
  }
}

function toggleInfo() {
  var opening = document.body.classList.contains('info-collapsed');
  closeAllPanels();
  if (opening) {
    document.body.classList.remove('info-collapsed');
  }
}

// ── Multi-tab player system ─────────────────────────────────────
const videoTabs = {}; // videoId → { pane, tabBtn }
var videoTabOrder = []; // insertion-ordered list of videoIds (numbers)
var parallelMode = localStorage.getItem('parallelMode') === '1';


function escHtml(s) {
  return String(s).replace(/&/g,'&amp;').replace(/</g,'&lt;').replace(/>/g,'&gt;').replace(/"/g,'&quot;');
}

async function openTab(videoId, title) {
  // If already open, just switch to it
  if (videoTabs[videoId]) {
    activateTab(videoId);
    document.body.classList.remove('lib-open', 'cfg-open');
    return;
  }

  const resp = await fetch('/play/' + videoId);
  if (!resp.ok) return;
  const html = await resp.text();

  // Parse response into a DocumentFragment
  const tmpl = document.createElement('template');
  tmpl.innerHTML = html;
  const frag = tmpl.content;

  // Process htmx OOB swaps (e.g. #info-panel)
  frag.querySelectorAll('[hx-swap-oob]').forEach(function(el) {
    var target = document.getElementById(el.id);
    if (target) { target.innerHTML = el.innerHTML; htmx.process(target); }
    el.remove();
  });

  // Create tab pane from remaining fragment
  var pane = document.createElement('div');
  pane.className = 'tab-pane';
  pane.appendChild(frag);

  document.getElementById('tab-panes').appendChild(pane);

  // In parallel mode, stagger play() to avoid all videos decoding at once.
  // Capture the current tab count before adding this tab to videoTabs —
  // that count becomes this tab's stagger index (0 = first, 1 = second, …).
  var staggerIndex = parallelMode ? videoTabOrder.length : 0;

  // Re-execute inline scripts (progress tracking etc.)
  pane.querySelectorAll('script').forEach(function(orig) {
    var s = document.createElement('script');
    s.textContent = orig.textContent;
    document.head.appendChild(s).remove();
    orig.remove();
  });
  htmx.process(pane);

  // Apply stagger: pause the just-started video and reschedule play().
  if (parallelMode && staggerIndex > 0) {
    var vidEl = pane.querySelector('video');
    if (vidEl) {
      vidEl.pause();
      setTimeout(function() {
        if (!vidEl.paused) return; // user already interacted
        var p = vidEl.play();
        if (p) p.catch(function(){});
      }, staggerIndex * 50);
    }
  }

  // Create tab button
  var tabBtn = document.createElement('div');
  tabBtn.className = 'tab-btn';
  tabBtn.title = title;
  tabBtn.onclick = function() { activateTab(videoId); };
  tabBtn.innerHTML =
    '<span class="tab-label">' + escHtml(title) + '</span>' +
    '<button class="tab-close" onclick="event.stopPropagation();closeTab(' + videoId + ')" aria-label="Close tab">✕</button>';
  document.getElementById('tab-strip').appendChild(tabBtn);

  videoTabs[videoId] = { pane: pane, tabBtn: tabBtn, meta: null };
  videoTabOrder.push(videoId);
  // Fetch JSON metadata for the parallel info panel
  fetch('/api/videos/' + videoId).then(function(r) { return r.ok ? r.json() : null; })
    .then(function(m) {
      if (m && videoTabs[videoId]) videoTabs[videoId].meta = m;
      if (effectiveParallel()) buildParallelInfo();
    }).catch(function(){});
  activateTab(videoId);
  updateTabStrip();
  if (progressPanelOpen && effectiveParallel()) rebuildProgressPanel();
  document.body.classList.remove('lib-open');
}

// Returns true when parallel layout should actually be active.
// parallelMode is the user's *preference*; we only engage it when ≥2 tabs are open.
function effectiveParallel() { return parallelMode && videoTabOrder.length > 1; }

function activateTab(videoId) {
  videoTabOrder.forEach(function(id) {
    var t = videoTabs[id];
    var active = (id === videoId);
    t.pane.classList.toggle('active', active);
    t.tabBtn.classList.toggle('active', active);
    // Pause/hide non-active panes in single-view mode.
    if (!effectiveParallel() && !active) {
      var v = t.pane.querySelector('video');
      if (v && !v.paused) v.pause();
    }
  });
  // Refresh info panel: compact cards in parallel mode, full panel in single.
  if (effectiveParallel()) {
    buildParallelInfo();
  } else {
    fetch('/play/' + videoId).then(function(r) { return r.text(); }).then(function(html) {
      var frag = document.createElement('template');
      frag.innerHTML = html;
      frag.content.querySelectorAll('[hx-swap-oob]').forEach(function(el) {
        var target = document.getElementById(el.id);
        if (target) { target.innerHTML = el.innerHTML; htmx.process(target); }
        el.remove();
      });
    }).catch(function(){});
  }
}

function closeTab(videoId) {
  var tab = videoTabs[videoId];
  if (!tab) return;
  // Pause the video before removing
  var v = tab.pane.querySelector('video');
  if (v) v.pause();
  tab.pane.remove();
  tab.tabBtn.remove();
  delete videoTabs[videoId];
  videoTabOrder = videoTabOrder.filter(function(id) { return id !== videoId; });
  var remaining = videoTabOrder;
  if (remaining.length > 0) {
    activateTab(remaining[remaining.length - 1]);
  } else {
    // Save where that video stopped before the shelves are read again.
    setTimeout(function() { progressBatcher.flush(); }, 50);
    setTimeout(refreshShelves, 400);
    document.getElementById('info-panel').innerHTML = '<p style="color:#555;font-size:0.82rem">Select a video to see details.</p>';
  }
  updateTabStrip();
  if (progressPanelOpen && effectiveParallel()) rebuildProgressPanel();
  if (effectiveParallel()) buildParallelInfo();
}

function updateTabStrip() {
  var count = videoTabOrder.length;
  document.getElementById('tab-strip').style.display = count > 1 ? 'flex' : 'none';
  document.getElementById('home').style.display = count ? 'none' : '';
  updateParallelLayout();
}

function updateParallelLayout() {
  var count = videoTabOrder.length;
  var panes = document.getElementById('tab-panes');
  var btn = document.getElementById('parallel-mode-btn');
  if (parallelMode && count > 1) {
    document.body.classList.add('parallel-mode');
    // columns: 2 for ≤2, 2 for ≤4, 3 for 5+
    var cols = count <= 2 ? 2 : count <= 4 ? 2 : 3;
    var rows = Math.ceil(count / cols);
    panes.style.gridTemplateColumns = 'repeat(' + cols + ', 1fr)';
    panes.style.gridTemplateRows = 'repeat(' + rows + ', 1fr)';
  } else {
    document.body.classList.remove('parallel-mode');
    panes.style.gridTemplateColumns = '';
    panes.style.gridTemplateRows = '';
  }
  if (btn) btn.classList.toggle('active', parallelMode);
  // sync progress panel visibility whenever layout changes
  applyProgressPanel();
  if (effectiveParallel()) {
    buildParallelInfo();
  }
}

// Switch to single-view and focus the given video tab.
function focusSingleTab(videoId) {
  parallelMode = false;
  localStorage.setItem('parallelMode', '0');
  // Pause all other videos.
  videoTabOrder.forEach(function(id) {
    if (id === videoId) return;
    var v = videoTabs[id] && videoTabs[id].pane.querySelector('video');
    if (v && !v.paused) v.pause();
  });
  updateParallelLayout();
  activateTab(videoId);
}

function toggleParallelMode() {
  parallelMode = !parallelMode;
  localStorage.setItem('parallelMode', parallelMode ? '1' : '0');
  if (!parallelMode) {
    // switching to single — pause all but the focused tab
    var activeId = null;
    videoTabOrder.forEach(function(id) {
      var t = videoTabs[id];
      if (t.tabBtn.classList.contains('active')) { activeId = id; return; }
      var v = t.pane.querySelector('video');
      if (v && !v.paused) v.pause();
    });
    updateParallelLayout();
    // restore full info panel for the active tab
    if (activeId) activateTab(Number(activeId));
  } else {
    updateParallelLayout();
  }
}

// ── Parallel progress panel ──────────────────────────────────────
var progressPanelOpen = localStorage.getItem('progressPanel') === '1';
var progressPollInterval = null;

function toggleProgressPanel() {
  progressPanelOpen = !progressPanelOpen;
  localStorage.setItem('progressPanel', progressPanelOpen ? '1' : '0');
  applyProgressPanel();
}

function applyProgressPanel() {
  var btn = document.getElementById('progress-panel-btn');
  if (btn) btn.classList.toggle('active', progressPanelOpen);
  document.body.classList.toggle('progress-panel-open', progressPanelOpen);
  if (progressPanelOpen && effectiveParallel()) {
    rebuildProgressPanel();
    startProgressPoll();
  } else {
    stopProgressPoll();
  }
}

// Cache of { fill, timeEl, video } per id — rebuilt by rebuildProgressPanel.
var progressRefs = {};

function rebuildProgressPanel() {
  var panel = document.getElementById('parallel-progress-panel');
  if (!panel) return;
  panel.innerHTML = '';
  progressRefs = {};
  videoTabOrder.forEach(function(id) {
    var t = videoTabs[id];
    var title = t.tabBtn.querySelector('.tab-label').textContent;
    var row = document.createElement('div');
    row.className = 'pp-row';
    var fillId = 'pp-fill-' + id;
    var timeId = 'pp-time-' + id;
    row.innerHTML =
      '<span class="pp-title" title="' + escHtml(title) + '">' + escHtml(title) + '</span>' +
      '<div class="pp-bar" data-vid-id="' + id + '"><div class="pp-fill" id="' + fillId + '" style="width:0%"></div></div>' +
      '<span class="pp-time" id="' + timeId + '">--:-- / --:--</span>';
    panel.appendChild(row);
    progressRefs[id] = {
      fill: row.querySelector('.pp-fill'),
      timeEl: row.querySelector('.pp-time'),
      video: t.pane.querySelector('video')
    };
  });
  // Seek on click
  panel.querySelectorAll('.pp-bar').forEach(function(bar) {
    bar.addEventListener('click', function(e) {
      var ref = progressRefs[bar.dataset.vidId];
      if (!ref || !ref.video || !ref.video.duration) return;
      ref.video.currentTime = (e.offsetX / bar.offsetWidth) * ref.video.duration;
    });
  });
}

function startProgressPoll() {
  if (progressPollInterval) return;
  progressPollInterval = setInterval(tickProgress, 1000);
}

function stopProgressPoll() {
  clearInterval(progressPollInterval);
  progressPollInterval = null;
}

function tickProgress() {
  Object.keys(progressRefs).forEach(function(id) {
    var ref = progressRefs[id];
    var v = ref.video;
    if (!v) return;
    var pct = v.duration ? (v.currentTime / v.duration * 100) : 0;
    ref.fill.style.width = pct + '%';
    ref.timeEl.textContent = fmtTime(v.currentTime) + ' / ' + fmtTime(v.duration || 0);
  });
}

function fmtTime(s) {
  if (!isFinite(s) || s < 0) return '--:--';
  var h = Math.floor(s / 3600);
  var m = Math.floor((s % 3600) / 60);
  var sec = Math.floor(s % 60);
  if (h > 0) return h + ':' + (m < 10 ? '0' : '') + m + ':' + (sec < 10 ? '0' : '') + sec;
  return m + ':' + (sec < 10 ? '0' : '') + sec;
}

// ── Page Visibility API — pause/resume all videos when tab is hidden ──
document.addEventListener('visibilitychange', function() {
  if (!parallelMode) return;
  if (document.hidden) {
    // Browser tab became hidden — pause everything to free decode resources.
    videoTabOrder.forEach(function(id) {
      var v = videoTabs[id].pane.querySelector('video');
      if (v && !v.paused) {
        v._pausedByVisibility = true;
        v.pause();
      }
    });
    stopProgressPoll();
  } else {
    // Browser tab is visible again — resume only videos we paused.
    videoTabOrder.forEach(function(id) {
      var v = videoTabs[id].pane.querySelector('video');
      if (v && v._pausedByVisibility) {
        v._pausedByVisibility = false;
        var p = v.play();
        if (p) p.catch(function(){});
      }
    });
    if (progressPanelOpen) startProgressPoll();
  }
});

var piExpanded = {}; // tracks which card IDs are expanded

function buildParallelInfo() {
  var panel = document.getElementById('info-panel');
  if (!panel) return;
  panel.innerHTML = '';
  var wrap = document.createElement('div');
  wrap.style.cssText = 'display:flex;gap:0.4rem;flex-wrap:wrap;align-items:flex-start;width:100%';
  videoTabOrder.forEach(function(id) {
    var t = videoTabs[id];
    var m = t.meta || {};
    var isActive = t.tabBtn.classList.contains('active');
    var isOpen = !!piExpanded[id];
    var card = document.createElement('div');
    card.className = 'pi-card' + (isActive ? ' pi-active' : '') + (isOpen ? ' pi-open' : '');
    card.dataset.piId = id;
    card.onclick = function(e) {
      if (e.target.closest('button')) return;
      piExpanded[id] = !piExpanded[id];
      activateTab(Number(id)); // rebuilds panel with updated state + updates active outline
    };

    // Header: title + chevron
    var prefix = m.rating === 2 ? '★ ' : m.rating === 1 ? '♥ ' : '';
    var titleText = escHtml(prefix + (m.show || m.title || ''));
    var html = '<div class="pi-header"><div class="pi-title">' + titleText + '</div><span class="pi-chevron">▾</span></div>';

    // Episode line
    var epParts = [];
    if (m.season) epParts.push('S' + m.season);
    if (m.episode) epParts.push('E' + m.episode);
    var epLabel = m.episode_title || (m.show && m.title !== m.show ? m.title : '');
    if (epLabel) epParts.push('\u201c' + epLabel + '\u201d');
    if (epParts.length) html += '<div class="pi-ep">' + escHtml(epParts.join(' \u00b7 ')) + '</div>';

    // Meta line: type · duration · watched
    var metaParts = [];
    if (m.type) metaParts.push(m.type);
    if (m.duration_s) metaParts.push(fmtTime(m.duration_s));
    if (m.watched_at) metaParts.push('✓ watched');
    if (metaParts.length) html += '<div class="pi-meta">' + escHtml(metaParts.join(' \u00b7 ')) + '</div>';

    // Expanded section
    html += '<div class="pi-expand">';

    // Additional detail fields
    var fields = [
      ['Genre',   m.genre],
      ['Channel', m.channel],
      ['Studio',  m.studio],
      ['Actors',  m.actors],
      ['Aired',   m.air_date],
    ];
    fields.forEach(function(f) {
      if (f[1]) html += '<div class="pi-field"><b>' + escHtml(f[0]) + ':</b> ' + escHtml(f[1]) + '</div>';
    });

    // Action buttons
    html += '<div class="pi-actions">' +
      '<button class="btn-sm" style="font-size:0.7rem" ' +
        'onclick="htmx.ajax(\'GET\',\'/videos/' + id + '/quick-label\',{target:\'#quick-label-modal\',swap:\'innerHTML\'})">⊕ Quick label</button>' +
      '<button class="btn-sm pi-move-btn" data-pi-move="' + id + '" style="font-size:0.7rem">↷ Move…</button>' +
      '<button class="btn-sm btn-danger pi-del-trigger-' + id + '" style="font-size:0.7rem">⌦ Delete…</button>' +
      '</div>';

    // Move-to-folder row
    html += '<div class="pi-move-row" data-pi-move="' + id + '">' +
      '<select class="input-dark" style="font-size:0.72rem;width:100%;padding:0.2rem 0.3rem;margin-top:0.3rem">' +
        '<option value="">Move to folder…</option>' +
      '</select>' +
      '<div class="pi-move-err" data-pi-move="' + id + '"></div>' +
      '</div>';

    // Delete confirmation
    html += '<div class="pi-del-confirm" id="pi-del-confirm-' + id + '">' +
      '<div style="font-size:0.72rem;color:#bbb">Delete <strong>' + escHtml(m.title || m.show || '') + '</strong>?</div>' +
      '<div class="pi-del-confirm-btns">' +
      '<button class="btn-sm" style="font-size:0.7rem" onclick="piDelete(' + id + ',false)">Remove</button>' +
      '<button class="btn-sm btn-danger" style="font-size:0.7rem" onclick="piDelete(' + id + ',true)">Delete file</button>' +
      '<button class="btn-sm btn-ghost" style="font-size:0.7rem" ' +
        'onclick="document.getElementById(\'pi-del-confirm-' + id + '\').classList.remove(\'open\')">Cancel</button>' +
      '</div></div>';

    html += '</div>'; // close pi-expand

    card.innerHTML = html;

    // Wire move button and select after innerHTML is set
    var moveBtn = card.querySelector('.pi-move-btn[data-pi-move="' + id + '"]');
    if (moveBtn) {
      moveBtn.addEventListener('click', function(e) {
        e.stopPropagation();
        piShowMoveSelect(id);
      });
    }
    var moveSel = card.querySelector('.pi-move-row[data-pi-move="' + id + '"] select');
    if (moveSel) {
      moveSel.addEventListener('change', function(e) {
        e.stopPropagation();
        var dirId = moveSel.value;
        if (!dirId) return;
        moveSel.value = '';
        piMoveVideo(id, dirId);
      });
      // Prevent card-click collapsing when interacting with the select
      moveSel.addEventListener('click', function(e) { e.stopPropagation(); });
    }

    // Wire delete trigger after innerHTML is set
    var delTrigger = card.querySelector('.pi-del-trigger-' + id);
    if (delTrigger) {
      delTrigger.addEventListener('click', function(e) {
        e.stopPropagation();
        var confirm = document.getElementById('pi-del-confirm-' + id);
        if (confirm) confirm.classList.toggle('open');
      });
    }

    wrap.appendChild(card);
  });
  panel.appendChild(wrap);
}

// ── Parallel-mode move ───────────────────────────────────────────
var piDirsCache = null; // [{id, path}] fetched once from /api/directories

function piShowMoveSelect(cardId) {
  var row = document.querySelector('.pi-move-row[data-pi-move="' + cardId + '"]');
  if (!row) return;
  if (row.classList.contains('open')) { row.classList.remove('open'); return; }
  var sel = row.querySelector('select');
  if (sel.dataset.loaded === '1') { row.classList.add('open'); return; }
  if (piDirsCache) {
    piPopulateDirSelect(sel, piDirsCache);
    row.classList.add('open');
  } else {
    fetch('/api/directories').then(function(r) { return r.json(); })
      .then(function(dirs) {
        piDirsCache = dirs;
        piPopulateDirSelect(sel, dirs);
        row.classList.add('open');
      }).catch(function() {});
  }
}

function piPopulateDirSelect(sel, dirs) {
  sel.innerHTML = '<option value="">Move to folder…</option>';
  dirs.forEach(function(d) {
    var opt = document.createElement('option');
    opt.value = d.id;
    opt.textContent = d.path;
    sel.appendChild(opt);
  });
  sel.dataset.loaded = '1';
}

function piMoveVideo(id, dirId) {
  var tab = videoTabs[id];
  if (!tab) return;
  var v = tab.pane.querySelector('video');
  if (!v) return;

  var savedTime = v.currentTime;
  v.pause();

  // Beachball overlay on the video pane
  var overlay = document.createElement('div');
  overlay.className = 'pi-moving-overlay';
  overlay.innerHTML = '<div class="pi-moving-spinner"></div><span>Moving file…</span>';
  tab.pane.appendChild(overlay);

  fetch('/videos/' + id + '/move', {
      method: 'POST',
      headers: {'Content-Type': 'application/x-www-form-urlencoded'},
      body: 'dir_id=' + encodeURIComponent(dirId)
    })
    .then(function(r) {
      return r.text().then(function(t) {
        if (!r.ok) throw new Error(t || 'Move failed (status ' + r.status + ')');
      });
    })
    .then(function() {
      // Refresh the sidebar immediately — don't wait for the video to reload.
      refreshVideoList();
      overlay.querySelector('span').textContent = 'Reloading…';
      // Same URL (/video/{id}) now serves from the new path — just reload.
      v.addEventListener('loadedmetadata', function() {
        var doPlay = function() {
          v.play().catch(function(){});
          overlay.remove();
          if (effectiveParallel()) buildParallelInfo();
        };
        if (savedTime > 0.1) {
          v.currentTime = savedTime;
          v.addEventListener('seeked', doPlay, {once: true});
        } else {
          doPlay();
        }
      }, {once: true});
      v.load();
    })
    .catch(function(err) {
      overlay.remove();
      v.play().catch(function(){});
      var errEl = document.querySelector('.pi-move-err[data-pi-move="' + id + '"]');
      if (errEl) {
        errEl.textContent = err.message || 'Move failed';
        errEl.style.display = 'block';
        setTimeout(function() { errEl.style.display = 'none'; }, 5000);
      }
    });
}
// ── end parallel-mode move ───────────────────────────────────────

// Open the single-view move panel and lazily load directory choices.
function openMovePanel(id) {
  var panel = document.getElementById('move-panel-' + id);
  if (!panel) return;
  panel.style.display = 'flex';
  var sel = document.getElementById('move-dir-sel-' + id);
  if (!sel || sel.dataset.loaded) return;
  fetch('/api/directories')
    .then(function(r) { return r.json(); })
    .then(function(dirs) {
      sel.innerHTML = '<option value="">Select directory\u2026</option>';
      dirs.forEach(function(d) {
        var opt = document.createElement('option');
        opt.value = d.id;
        opt.textContent = d.path;
        sel.appendChild(opt);
      });
      sel.dataset.loaded = '1';
    })
    .catch(function() { sel.innerHTML = '<option value="">Error loading directories</option>'; });
}

// Submit the single-view move form via fetch and refresh the library list.
function submitMoveVideo(id) {
  var sel = document.getElementById('move-dir-sel-' + id);
  var dirId = sel ? sel.value : '';
  if (!dirId) return;
  var subdir = (document.getElementById('move-subdir-' + id) || {}).value || '';
  var errEl = document.getElementById('move-err-' + id);
  if (errEl) errEl.textContent = '';

  // Pause and save position before the move so we can restore after reload.
  var v = document.getElementById('vid-' + id);
  var savedTime = v ? v.currentTime : 0;
  if (v) v.pause();

  var body = 'dir_id=' + encodeURIComponent(dirId);
  if (subdir) body += '&subdir=' + encodeURIComponent(subdir);
  fetch('/videos/' + id + '/move', {
    method: 'POST',
    headers: {'Content-Type': 'application/x-www-form-urlencoded'},
    body: body
  }).then(function(r) {
    return r.text().then(function(t) {
      if (!r.ok) throw new Error(t || 'Move failed (status ' + r.status + ')');
    });
  }).then(function() {
    document.getElementById('move-panel-' + id).style.display = 'none';
    refreshVideoList();

    // Update the on-disk path display.
    var pathEl = document.getElementById('video-path-' + id);
    if (pathEl) {
      var newDir = sel.options[sel.selectedIndex] ? sel.options[sel.selectedIndex].textContent : '';
      if (subdir && newDir) newDir = newDir + '/' + subdir;
      if (newDir) pathEl.textContent = newDir + '/' + pathEl.dataset.filename;
    }

    // Reload the video from its new server-side path, then restore position.
    if (v) {
      v.addEventListener('loadedmetadata', function() {
        var doPlay = function() { v.play().catch(function(){}); };
        if (savedTime > 0.1) {
          v.currentTime = savedTime;
          v.addEventListener('seeked', doPlay, {once: true});
        } else {
          doPlay();
        }
      }, {once: true});
      v.load();
    }
  }).catch(function(err) {
    if (errEl) errEl.textContent = err.message || 'Move failed';
    // Resume playback if the move failed.
    if (v && v.paused) v.play().catch(function(){});
  });
}

// Refresh the video list sidebar preserving current active filters.
function refreshVideoList() {
  var params = [];
  var searchEl = document.getElementById('video-search');
  if (searchEl && searchEl.value) params.push('q=' + encodeURIComponent(searchEl.value));
  var tagEl = document.getElementById('active-tag');
  if (tagEl && tagEl.value) params.push('tag_id=' + encodeURIComponent(tagEl.value));
  var ratingEl = document.getElementById('active-rating');
  if (ratingEl && ratingEl.value) params.push('rating=' + encodeURIComponent(ratingEl.value));
  var typeEl = document.getElementById('active-type');
  if (typeEl && typeEl.value) params.push('type=' + encodeURIComponent(typeEl.value));
  var url = '/videos' + (params.length ? '?' + params.join('&') : '');
  htmx.ajax('GET', url, {target: '#video-list', swap: 'innerHTML'});
}

// ── Random-video folder prefs ──────────────────────────────────────
// Persist which folder groups are included in random video selection.
function saveRandDirPrefs() {
  var cbs = document.querySelectorAll('.rand-dir-cb');
  var prefs = {};
  cbs.forEach(function(cb) { prefs[cb.dataset.group] = cb.checked; });
  try { localStorage.setItem('randDirPrefs', JSON.stringify(prefs)); } catch(_) {}
}

function applyRandDirPrefs() {
  var prefs;
  try { prefs = JSON.parse(localStorage.getItem('randDirPrefs') || 'null'); } catch(_) {}
  if (!prefs) return;
  document.querySelectorAll('.rand-dir-cb').forEach(function(cb) {
    if (Object.prototype.hasOwnProperty.call(prefs, cb.dataset.group)) {
      cb.checked = prefs[cb.dataset.group];
    }
  });
  applyAllFolderPrefBtns();
}

// ── Per-folder play settings (order + auto-advance) ───────────────
function getFolderPrefs(group) {
  try {
    var s = JSON.parse(localStorage.getItem('folderPrefs_' + group) || 'null');
    return { shuffle: !!(s && s.shuffle), autoAdvance: !!(s && s.autoAdvance) };
  } catch(_) { return { shuffle: false, autoAdvance: false }; }
}

function toggleFolderPref(btn) {
  var group = btn.dataset.group;
  var key = btn.dataset.pref;
  var prefs = getFolderPrefs(group);
  prefs[key] = !prefs[key];
  try { localStorage.setItem('folderPrefs_' + group, JSON.stringify(prefs)); } catch(_) {}
  applyFolderPrefBtn(btn, prefs[key]);
}

function applyFolderPrefBtn(btn, active) {
  btn.style.opacity = active ? '1' : '0.4';
  btn.style.color = active ? '#6f6' : '#aaa';
  btn.style.borderColor = active ? '#3a6a3a' : '#333';
  if (btn.dataset.pref === 'shuffle') {
    btn.title = active ? 'Play order: shuffle (click for in order)' : 'Play order: in order (click for shuffle)';
  } else {
    btn.title = active ? 'Auto-advance: on (click to disable)' : 'Auto-advance: off (click to enable)';
  }
}

function applyAllFolderPrefBtns() {
  document.querySelectorAll('.folder-pref-btn').forEach(function(btn) {
    var prefs = getFolderPrefs(btn.dataset.group);
    applyFolderPrefBtn(btn, prefs[btn.dataset.pref]);
  });
}

// Pick a random video from enabled groups, falling back to the server
// when all groups are checked (or no checkboxes exist yet).
function pickRandomVideo() {
  // If any search/filter is active, restrict to the currently visible results.
  var q      = document.getElementById('video-search').value;
  var tag    = document.getElementById('active-tag').value;
  var rating = document.getElementById('active-rating').value;
  var type   = document.getElementById('active-type').value;
  if (q || tag || rating || type) {
    var ids = Array.from(document.querySelectorAll('#video-list li[data-video-id]'))
                   .map(function(li) { return parseInt(li.dataset.videoId, 10); });
    if (ids.length === 0) return Promise.resolve(null);
    var id = ids[Math.floor(Math.random() * ids.length)];
    return fetch('/api/videos/' + id).then(function(r) { return r.ok ? r.json() : null; });
  }
  // No active filter — existing folder-checkbox logic follows unchanged.
  var cbs = Array.from(document.querySelectorAll('.rand-dir-cb'));
  var unchecked = cbs.filter(function(cb) { return !cb.checked; });
  // If every group is enabled (or no groups visible), use the server endpoint.
  if (cbs.length === 0 || unchecked.length === 0) {
    return fetch('/random-video').then(function(r) { return r.ok ? r.json() : null; });
  }
  // Collect all video IDs from checked groups only.
  var ids = [];
  cbs.forEach(function(cb) {
    if (!cb.checked) return;
    var details = cb.closest('details');
    if (!details) return;
    details.querySelectorAll('li[data-video-id]').forEach(function(li) {
      ids.push(parseInt(li.dataset.videoId, 10));
    });
  });
  if (ids.length === 0) {
    return fetch('/random-video').then(function(r) { return r.ok ? r.json() : null; });
  }
  var id = ids[Math.floor(Math.random() * ids.length)];
  return fetch('/api/videos/' + id).then(function(r) { return r.ok ? r.json() : null; });
}

function piDelete(id, deleteFile) {
  fetch('/videos/' + id + (deleteFile ? '/file' : ''), {method: 'DELETE'})
    .then(function(r) {
      if (r.ok) {
        delete piExpanded[id];
        closeTab(id);
        refreshVideoList();
      }
    }).catch(function(){});
}

// Suppress the 60s auto-poll while multi-select mode is active so the
// DOM isn't replaced under the user (which would lose selection highlights
// and folder open state).
document.getElementById('video-list').addEventListener('htmx:beforeRequest', function(e) {
  if (document.body.classList.contains('multi-select-mode')) {
    e.preventDefault();
  }
});

// Lazy-load folder contents when a <details> is first opened.
document.getElementById('video-list').addEventListener('toggle', function(e) {
  if (e.target.tagName === 'DETAILS' && e.target.open) {
    var content = e.target.querySelector('.folder-content');
    if (content && !content.dataset.loaded) {
      content.dataset.loaded = '1';
      htmx.trigger(content, 'loadFolder');
    }
  }
}, true);

// Before the video list is swapped, snapshot which folders are open so we
// can restore them after the new HTML lands.
// Only fire for top-level #video-list swaps — child swaps (e.g. folder
// lazy-load, "Show more") bubble up but must not retrigger the snapshot.
document.getElementById('video-list').addEventListener('htmx:beforeSwap', function(evt) {
  if (!evt.target || evt.target.id !== 'video-list') return;
  window._openGroups = new Set();
  this.querySelectorAll('details[data-group][open]').forEach(function(d) {
    window._openGroups.add(d.dataset.group);
  });
});

// Re-apply folder checkbox prefs after every htmx settle that targets #video-list.
// This covers the auto-poll (every 60s), refreshVideoList(), tag/rating filters, etc.
document.body.addEventListener('htmx:afterSettle', function(evt) {
  if (evt.target && evt.target.id === 'video-list') applyRandDirPrefs();
});

// After the video list settles, restore folder open state and multi-select
// highlights (the JS _msIDs Set survives reloads but the DOM classes don't).
// Guard: only run on top-level #video-list swaps, not child swaps from
// folder lazy-load or "Show more" (which bubble up).
document.getElementById('video-list').addEventListener('htmx:afterSettle', function(evt) {
  if (!evt.target || evt.target.id !== 'video-list') return;
  // Restore folder open state and re-trigger lazy loading
  if (window._openGroups && window._openGroups.size) {
    this.querySelectorAll('details[data-group]').forEach(function(d) {
      if (window._openGroups.has(d.dataset.group)) {
        d.open = true;
        var content = d.querySelector('.folder-content');
        if (content) {
          content.dataset.loaded = '1';
          htmx.trigger(content, 'loadFolder');
        }
      }
    });
  }
  // Re-apply multi-select highlights from _msIDs
  if (typeof _msIDs !== 'undefined' && _msIDs.size > 0) {
    this.querySelectorAll('.vid-select-cb').forEach(function(cb) {
      var id = Number(cb.dataset.vid);
      if (_msIDs.has(id)) {
        cb.textContent = '\u2611';
        cb.closest('li').classList.add('lib-selected');
      }
    });
    document.getElementById('ms-count').textContent = _msIDs.size + ' selected';
  }
});

// ── Shelves: continue watching, recently watched, recently added ──
// All fill the home screen; the library shows the first, which steps aside
// while the list is being searched or filtered.
function refreshShelves() {
  return fetch('/home').then(function(r) { return r.ok ? r.text() : null; }).then(function(html) {
    if (html === null) return;
    document.querySelectorAll('.shelves').forEach(function(el) {
      var scrolled = Array.from(el.querySelectorAll('.shelf-row')).map(function(row) { return row.scrollLeft; });
      el.innerHTML = html;
      el.querySelectorAll('.shelf-row').forEach(function(row, i) { row.scrollLeft = scrolled[i] || 0; });
    });
  }).catch(function(){});
}

function removeFromHistory(id) {
  fetch('/videos/' + id + '/progress', {method: 'DELETE'}).then(function(r) {
    if (!r.ok) return;
    refreshShelves();
    refreshVideoList();
  }).catch(function(){});
}

function playRandom() {
  pickRandomVideo().then(function(d) { if (d) openTab(d.id, d.title); });
}

document.getElementById('video-list').addEventListener('htmx:afterSettle', function(evt) {
  if (!evt.target || evt.target.id !== 'video-list') return;
  var filtered = ['video-search', 'active-tag', 'active-rating', 'active-type'].some(function(id) {
    return document.getElementById(id).value;
  });
  document.getElementById('lib-shelves').style.display = filtered ? 'none' : '';
  refreshShelves();
});

if (document.body.dataset.autoplayRandom) {
document.getElementById('video-list').addEventListener('htmx:afterSettle', playRandom, {once: true});
}

// ── Drag-to-move: video rows → directory targets ─────────────────
(function () {
  var draggingId = null;

  // dragstart: fired on video rows (delegated from document)
  document.addEventListener('dragstart', function (e) {
    var li = e.target.closest('li[data-video-id]');
    if (!li) return;
    draggingId = li.dataset.videoId;
    e.dataTransfer.setData('text/plain', draggingId);
    e.dataTransfer.effectAllowed = 'move';
    li.classList.add('dragging');
  });

  document.addEventListener('dragend', function (e) {
    var li = e.target.closest('li[data-video-id]');
    if (li) li.classList.remove('dragging');
    draggingId = null;
  });

  // dragover / dragleave / drop on directory rows (delegated from document)
  document.addEventListener('dragover', function (e) {
    if (!draggingId) return;
    var li = e.target.closest('li[data-dir-id]');
    if (!li) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    li.classList.add('dir-drag-over');
  });

  document.addEventListener('dragleave', function (e) {
    var li = e.target.closest('li[data-dir-id]');
    if (li && !li.contains(e.relatedTarget)) {
      li.classList.remove('dir-drag-over');
    }
  });

  document.addEventListener('drop', function (e) {
    var li = e.target.closest('li[data-dir-id]');
    if (!li) return;
    e.preventDefault();
    li.classList.remove('dir-drag-over');
    var videoId = draggingId || e.dataTransfer.getData('text/plain');
    if (!videoId) return;
    var dirId = li.dataset.dirId;
    var fd = new FormData();
    fd.append('dir_id', dirId);
    fetch('/videos/' + videoId + '/move', {method: 'POST', body: fd})
      .then(function (resp) {
        if (!resp.ok) {
          resp.text().then(function (msg) {
            alert('Move failed: ' + msg);
          });
          return;
        }
        htmx.ajax('GET', '/videos', {target: '#video-list', swap: 'innerHTML'});
        htmx.ajax('GET', '/directories', {target: '#directories', swap: 'innerHTML'});
      });
  });
})();

// ── Drag-and-drop import ────────────────────────────────────────
(function () {
  var VIDEO_EXTS = /\.(mp4|mkv|avi|mov|webm|flv|wmv|m4v|ts|m2ts|vob|ogv|3gp|mpeg|mpg|divx|xvid)$/i;

  function isVideoFile(name) { return VIDEO_EXTS.test(name); }

  // Recursively collect File objects from a FileSystemEntry.
  // Handles readEntries pagination (max 100 entries per batch).
  function collectFiles(entry) {
    return new Promise(function (resolve) {
      if (entry.isFile) {
        entry.file(function (f) { resolve([f]); }, function () { resolve([]); });
      } else if (entry.isDirectory) {
        var reader = entry.createReader();
        var all = [];
        function readBatch() {
          reader.readEntries(function (batch) {
            if (!batch.length) {
              Promise.all(all.map(collectFiles)).then(function (arrs) {
                resolve(arrs.reduce(function (a, b) { return a.concat(b); }, []));
              });
              return;
            }
            all = all.concat(Array.from(batch));
            readBatch();
          }, function () { resolve([]); });
        }
        readBatch();
      } else {
        resolve([]);
      }
    });
  }

  var zone = document.getElementById('drop-zone');
  var statusEl = document.getElementById('drop-status');

  zone.addEventListener('dragover', function (e) {
    e.preventDefault();
    zone.style.borderColor = '#4a9a4a';
    zone.style.color = '#8f8';
  });
  zone.addEventListener('dragleave', function () {
    zone.style.borderColor = '#444';
    zone.style.color = '#666';
  });
  zone.addEventListener('drop', function (e) {
    e.preventDefault();
    zone.style.borderColor = '#444';
    zone.style.color = '#666';

    var dirId = document.getElementById('drop-dir-select').value;
    if (!dirId) {
      statusEl.textContent = '⚠ Select a target directory first.';
      return;
    }

    var items = Array.from(e.dataTransfer.items || []);
    var entries = items.map(function (it) {
      return it.webkitGetAsEntry && it.webkitGetAsEntry();
    }).filter(Boolean);

    if (!entries.length) {
      statusEl.textContent = '⚠ No items dropped.';
      return;
    }

    statusEl.textContent = 'Collecting files…';

    Promise.all(entries.map(collectFiles)).then(function (arrs) {
      var files = arrs.reduce(function (a, b) { return a.concat(b); }, [])
                     .filter(function (f) { return isVideoFile(f.name); });
      if (!files.length) {
        statusEl.textContent = '⚠ No supported video files found.';
        return;
      }
      var total = files.length;
      var done = 0;
      var errors = 0;

      function uploadNext(idx) {
        if (idx >= files.length) {
          var msg = '✓ ' + (done - errors) + ' / ' + total + ' files imported.';
          if (errors) msg += ' (' + errors + ' failed)';
          statusEl.textContent = msg;
          // Refresh video list
          htmx.ajax('GET', '/videos', {target: '#video-list', swap: 'innerHTML'});
          return;
        }
        var f = files[idx];
        statusEl.textContent = 'Uploading ' + f.name + ' (' + (idx + 1) + ' / ' + total + ')…';
        var fd = new FormData();
        fd.append('file', f);
        fd.append('dir_id', dirId);
        fd.append('filename', f.name);
        fetch('/import/upload', {method: 'POST', body: fd}).then(function (resp) {
          done++;
          if (!resp.ok) errors++;
          uploadNext(idx + 1);
        }).catch(function () {
          done++; errors++;
          uploadNext(idx + 1);
        });
      }
      uploadNext(0);
    });
  });
})();

// ── Tag filter toggle ───────────────────────────────────────────
function toggleTagFilter(tagID, tagName) {
  var at     = document.getElementById('active-tag');
  var atName = document.getElementById('active-tag-name');
  if (at.value == tagID) {
    at.value     = '';
    atName.value = '';
    htmx.ajax('GET', '/videos', {target: '#video-list', swap: 'innerHTML'});
  } else {
    at.value     = tagID;
    atName.value = tagName || '';
    document.getElementById('video-search').value  = '';
    document.getElementById('active-rating').value = '';
    updateRatingBtns();
    htmx.ajax('GET', '/videos?tag_id=' + tagID, {target: '#video-list', swap: 'innerHTML'});
  }
  updateTagBtns();
}

function updateTagBtns() {
  var at     = document.getElementById('active-tag');
  var atName = document.getElementById('active-tag-name');
  var bar    = document.getElementById('selected-tags-bar');

  // Rebuild the chip bar
  bar.innerHTML = '';
  if (at.value && atName.value) {
    var chip = document.createElement('button');
    chip.className = 'btn-sm';
    chip.style.cssText = 'border-radius:12px;background:#1a3a2a;border-color:#4a9a4a;color:#8f8';
    var colon = atName.value.indexOf(':');
    if (colon !== -1) {
      var ns = document.createElement('span');
      ns.style.cssText = 'opacity:0.45;font-size:0.75em';
      ns.textContent = atName.value.slice(0, colon + 1);
      chip.appendChild(ns);
      chip.appendChild(document.createTextNode(atName.value.slice(colon + 1)));
    } else {
      chip.textContent = atName.value;
    }
    (function(id, name) {
      chip.onclick = function() { toggleTagFilter(id, name); };
    }(at.value, atName.value));
    bar.appendChild(chip);
    bar.style.display = '';
  } else {
    bar.style.display = 'none';
  }

  // Update active class on visible tag filter buttons (existing behaviour)
  document.querySelectorAll('.tag-filter-btn').forEach(function(btn) {
    var id = btn.id.replace('tag-btn-', '');
    btn.classList.toggle('btn-active-filter', id === String(at.value));
  });
}

// ── Rating filter toggle ────────────────────────────────────────
function toggleRatingFilter(rating) {
  var ar = document.getElementById('active-rating');
  if (ar.value == rating) {
    // Already active — clicking again clears the filter.
    ar.value = '';
    htmx.ajax('GET', '/videos', {target: '#video-list', swap: 'innerHTML'});
  } else {
    ar.value = rating;
    document.getElementById('video-search').value = '';
    document.getElementById('active-tag').value = '';
    htmx.ajax('GET', '/videos?rating=' + rating, {target: '#video-list', swap: 'innerHTML'});
  }
  updateRatingBtns();
}

function updateRatingBtns() {
  var ar = document.getElementById('active-rating').value;
  [1, 2].forEach(function(r) {
    var btn = document.getElementById('rating-btn-' + r);
    if (btn) btn.classList.toggle('btn-active-filter', String(r) === String(ar));
  });
}

function toggleTypeFilter(type) {
  var at = document.getElementById('active-type');
  if (at.value === type) {
    at.value = '';
  } else {
    at.value = type;
  }
  // build query string preserving other filters
  var params = [];
  var searchVal = document.getElementById('video-search').value;
  if (searchVal) params.push('q=' + encodeURIComponent(searchVal));
  var tagVal = document.getElementById('active-tag').value;
  if (tagVal) params.push('tag_id=' + encodeURIComponent(tagVal));
  var ratingVal = document.getElementById('active-rating').value;
  if (ratingVal) params.push('rating=' + encodeURIComponent(ratingVal));
  if (at.value) params.push('type=' + encodeURIComponent(at.value));
  var url = '/videos' + (params.length ? '?' + params.join('&') : '');
  htmx.ajax('GET', url, {target: '#video-list', swap: 'innerHTML'});
  updateRatingBtns();
  updateTagBtns();
}

// Keyboard shortcuts: L=library  I=scroll-to-info  S=settings  →=random  Esc=close all
// ── Roku live-detection ───────────────────────────────────────────
// Poll /roku/connected every 4 s. Toggle .roku-live on <body> so the
// Cast button appears only when the Roku app is running or can be opened.
if (document.body.dataset.rokuEnabled) {
(function() {
  function checkRoku() {
    fetch('/roku/connected').then(function(r) {
      document.body.classList.toggle('roku-live', r.status === 200);
    }).catch(function() {
      document.body.classList.remove('roku-live');
    });
  }
  checkRoku();
  setInterval(checkRoku, 4000);
})();
}

// Returns the <video> element of the active (or only) tab pane.
function activeVideo() {
  var active = document.querySelector('.tab-pane.active');
  if (!active) active = document.querySelector('.tab-pane');
  return active ? active.querySelector('video') : null;
}

// Keyboard shortcuts: L=library  I=scroll-to-info  S=settings  →=random  Esc=close all
// Space=play/pause  P=parallel  F=fullscreen  M=mute  N=next-unwatched
// J=seek-10s  K=seek+10s  ←=seek-5s
document.addEventListener('keydown', function(e) {
  if (e.target.matches('input, textarea, select') || e.target.isContentEditable) return;
  if (e.ctrlKey || e.altKey || e.metaKey) return;
  if (e.key === 'l' || e.key === 'L') {
    toggleLib();
  } else if (e.key === 'i' || e.key === 'I') {
    document.getElementById('info-panel').scrollIntoView({behavior: 'smooth'});
  } else if (e.key === 's' || e.key === 'S') {
    toggleCfg();
  } else if (e.key === 'ArrowRight') {
    playRandom();
  } else if (e.key === 'Escape') {
    closeAllPanels();
    hideKbHelp();
  } else if (e.key === '?') {
    toggleKbHelp();
  } else if (e.key === ' ') {
    var v = activeVideo();
    if (v) { e.preventDefault(); if (v.paused) v.play(); else v.pause(); }
  } else if (e.key === 'p' || e.key === 'P') {
    toggleParallelMode();
  } else if (e.key === 'f' || e.key === 'F') {
    var v = activeVideo();
    if (v && v.requestFullscreen) v.requestFullscreen();
  } else if (e.key === 'm' || e.key === 'M') {
    var v = activeVideo();
    if (v) v.muted = !v.muted;
  } else if (e.key === 'n' || e.key === 'N') {
    var tid = document.getElementById('active-tag') ? document.getElementById('active-tag').value : '';
    fetch('/videos/next-unwatched' + (tid ? '?tag_id=' + tid : ''))
      .then(function(r){ if(!r.ok) throw r; return r.json(); })
      .then(function(d){ openTab(d.id, d.title); })
      .catch(function(){});
  } else if (e.key === 'j' || e.key === 'J') {
    var v = activeVideo();
    if (v) v.currentTime = Math.max(0, v.currentTime - 10);
  } else if (e.key === 'k' || e.key === 'K') {
    var v = activeVideo();
    if (v) v.currentTime = v.currentTime + 10;
  } else if (e.key === 'ArrowLeft') {
    var v = activeVideo();
    if (v) { e.preventDefault(); v.currentTime = Math.max(0, v.currentTime - 5); }
  }
});

function toggleKbHelp() {
  var m = document.getElementById('kb-help');
  m.style.display = (m.style.display === 'flex') ? 'none' : 'flex';
}
function hideKbHelp() {
  var m = document.getElementById('kb-help');
  if (m) m.style.display = 'none';
}
