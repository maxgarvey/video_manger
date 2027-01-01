/* library-extras.js — thumbnail previews, saving progress, folder backgrounds,
 * and the listeners for the context menu and the tag popup.
 *
 * Runs after the elements it looks up; see the end of index.html.
 */

// Open the trimmed video in a new tab when trim completes.
document.body.addEventListener('trimComplete', function(e) {
  var d = e.detail;
  if (d && d.videoId) openTab(d.videoId, d.title || 'Trimmed video');
});

// ── Thumbnail hover preview ──────────────────────────────────────
function showThumb(e, id) {
  var f = document.getElementById('thumb-float');
  var img = document.getElementById('thumb-float-img');
  if (!f || !img) return;
  img.src = '/videos/' + id + '/thumbnail';
  f.style.display = 'block';
  var x = e.clientX + 18, y = e.clientY - 90;
  if (x + 220 > window.innerWidth) x = e.clientX - 220;
  if (y < 8) y = e.clientY + 18;
  f.style.left = x + 'px';
  f.style.top = y + 'px';
}
function hideThumb() {
  var f = document.getElementById('thumb-float');
  if (f) f.style.display = 'none';
}

// ── Capture thumbnail from current video position ────────────────
function captureThumb(id) {
  var vid = document.getElementById('vid-' + id);
  var pos = (vid && vid.duration) ? (vid.currentTime / vid.duration).toFixed(4) : '0.5';
  var status = document.getElementById('thumb-status-' + id);
  if (status) status.textContent = '…';
  fetch('/videos/' + id + '/thumbnail?position=' + pos, {method: 'POST'})
    .then(function(r) {
      if (!r.ok) throw new Error(r.status);
      var t = Date.now();
      var img = document.getElementById('thumb-img-' + id);
      var wrap = document.getElementById('thumb-wrap-' + id);
      if (!img && wrap) {
        img = document.createElement('img');
        img.id = 'thumb-img-' + id;
        img.alt = 'Thumbnail';
        img.style.cssText = 'width:80px;height:auto;border:1px solid #444;border-radius:4px;display:block';
        wrap.appendChild(img);
      }
      if (img) {
        img.src = '/videos/' + id + '/thumbnail?t=' + t;
      }
      // Wire up hover preview on the sidebar button if it wasn't before
      var btn = document.querySelector('[data-id="' + id + '"]');
      if (btn && !btn._thumbHooked) {
        btn._thumbHooked = true;
        btn.addEventListener('mouseenter', function(e) { showThumb(e, id); });
        btn.addEventListener('mouseleave', hideThumb);
      }
      if (status) { status.textContent = '✓'; setTimeout(function(){ status.textContent=''; }, 2000); }
    })
    .catch(function() {
      if (status) { status.textContent = 'failed'; setTimeout(function(){ status.textContent=''; }, 3000); }
    });
}

var progressBatcher = (function() {
  var pending = {};  // videoID → position
  var timer = null;
  function flush() {
    var items = [];
    for (var id in pending) {
      items.push({id: Number(id), position: pending[id]});
    }
    pending = {};
    if (!items.length) return;
    if (items.length === 1) {
      navigator.sendBeacon('/videos/' + items[0].id + '/progress',
        new URLSearchParams({ position: items[0].position }));
    } else {
      navigator.sendBeacon('/videos/batch-progress',
        new Blob([JSON.stringify(items)], {type: 'application/json'}));
    }
  }
  function enqueue(videoID, position) {
    pending[videoID] = position;
    if (!timer) timer = setInterval(flush, 10000);
  }
  function remove(videoID) {
    delete pending[videoID];
    if (!Object.keys(pending).length && timer) {
      clearInterval(timer);
      timer = null;
    }
  }
  window.addEventListener('beforeunload', flush);
  return { enqueue: enqueue, remove: remove, flush: flush };
})();

// Re-apply group backgrounds after video list is re-rendered.
// Checkbox visibility is handled purely by CSS (body.multi-select-mode).
document.body.addEventListener('htmx:afterSettle', function(e) {
  if (e.detail.target && e.detail.target.id === 'video-list') {
    applyGroupBackgrounds();
  }
});

function applyGroupBackgrounds() {
  fetch('/api/folder-backgrounds')
    .then(function(r) { return r.json(); })
    .then(function(data) {
      Object.keys(data).forEach(function(show) {
        var imgPath = data[show];
        if (!imgPath) return;
        var els = document.querySelectorAll('#video-list details[data-group="' + CSS.escape(show) + '"]');
        els.forEach(function(el) {
          el.style.backgroundImage = 'url(/api/serve-image?path=' + encodeURIComponent(imgPath) + ')';
          el.classList.add('group-has-bg');
          var sum = el.querySelector('summary');
          if (sum) {
            sum.style.backgroundImage = 'url(/api/serve-image?path=' + encodeURIComponent(imgPath) + ')';
          }
        });
      });
    })
    .catch(function(){});
}

function setGroupBg(showName) {
  var path = prompt('Image path for "' + showName + '":\n(Leave empty to clear)');
  if (path === null) return;
  var fd = new FormData();
  fd.append('show', showName);
  fd.append('path', path.trim());
  fetch('/api/folder-background', {method: 'POST', body: fd})
    .then(function(r) {
      if (!r.ok) { alert('Failed to save background'); return; }
      applyGroupBackgrounds();
    });
}

// Use capture phase so this runs before any onclick/HTMX handlers on
// the underlying element — prevents accidental ✕ clicks etc. when
// the user clicks outside to dismiss the menu.
document.addEventListener('click', function(e) {
  var menu = document.getElementById('ctx-menu');
  if (menu.style.display === 'none') return;
  if (!menu.contains(e.target)) {
    e.stopImmediatePropagation();
    e.preventDefault();
    hideCtxMenu();
  }
}, true);
document.addEventListener('keydown', function(e) { if (e.key === 'Escape') hideCtxMenu(); });

// ── Tag "…More" popup ──────────────────────────────────────────────
var _tagMoreData = [];

function checkTagMoreBtn() {
  var list = document.querySelector('.tag-filter-list');
  var wrap = document.getElementById('tag-more-wrap');
  if (!list || !wrap) return;
  wrap.style.display = list.scrollHeight > list.clientHeight + 2 ? 'flex' : 'none';
}

function tagMoreOpen(e) {
  e.stopPropagation();
  var popup = document.getElementById('tag-more-popup');
  if (popup.style.display !== 'none') { popup.style.display = 'none'; return; }

  var btn = document.getElementById('tag-more-btn');
  var r = btn.getBoundingClientRect();
  popup.style.left = r.left + 'px';
  popup.style.top  = (r.bottom + 5) + 'px';
  popup.style.display = 'block';

  var input = document.getElementById('tag-more-search');
  input.value = '';
  input.focus();

  fetch('/api/tags')
    .then(function(r) { return r.json(); })
    .then(function(tags) {
      _tagMoreData = tags.sort(function(a, b) { return a.name.localeCompare(b.name); });
      tagMoreRender(_tagMoreData);
    });

  // Clamp to viewport after layout
  requestAnimationFrame(function() {
    var r2 = popup.getBoundingClientRect();
    if (r2.right  > window.innerWidth  - 4) popup.style.left = (window.innerWidth  - r2.width  - 4) + 'px';
    if (r2.bottom > window.innerHeight - 4) popup.style.top  = (r.top - r2.height  - 4) + 'px';
  });
}

function tagMoreFilter(q) {
  q = q.toLowerCase();
  tagMoreRender(_tagMoreData.filter(function(t) {
    return t.name.toLowerCase().indexOf(q) !== -1;
  }));
}

function tagMoreRender(tags) {
  var list  = document.getElementById('tag-more-list');
  var active = document.getElementById('active-tag');
  list.innerHTML = '';
  if (!tags.length) {
    list.innerHTML = '<span style="color:#555;font-size:0.78rem">No tags found</span>';
    return;
  }
  tags.forEach(function(t) {
    var btn = document.createElement('button');
    btn.className = 'btn-sm tag-filter-btn';
    btn.style.borderRadius = '12px';
    if (active && active.value == t.id) {
      btn.style.background    = '#1a3a2a';
      btn.style.borderColor   = '#4a9a4a';
      btn.style.color         = '#8f8';
    }
    // Display namespace tags with dimmed prefix
    var colon = t.name.indexOf(':');
    if (colon !== -1) {
      var ns   = document.createElement('span');
      ns.style.cssText = 'opacity:0.45;font-size:0.75em';
      ns.textContent   = t.name.slice(0, colon + 1);
      var val  = document.createTextNode(t.name.slice(colon + 1));
      btn.appendChild(ns);
      btn.appendChild(val);
    } else {
      btn.textContent = t.name;
    }
    btn.onclick = function() {
      toggleTagFilter(t.id, t.name);
      document.getElementById('tag-more-popup').style.display = 'none';
    };
    list.appendChild(btn);
  });
}

document.addEventListener('click', function(e) {
  var popup = document.getElementById('tag-more-popup');
  var btn   = document.getElementById('tag-more-btn');
  if (popup && !popup.contains(e.target) && e.target !== btn) {
    popup.style.display = 'none';
  }
});

// ── Context menu delete ────────────────────────────────────────────
function ctxDoDelete(mode) {
  var id = _ctx.id;
  hideCtxMenu();
  var url = '/videos/' + id + (mode === 'file' ? '/file' : '');
  fetch(url, {method: 'DELETE'})
    .then(function(r) { return r.text(); })
    .then(function(html) {
      document.getElementById('video-list').innerHTML = html;
      htmx.process(document.getElementById('video-list'));
      applyRandDirPrefs();
    });
}
