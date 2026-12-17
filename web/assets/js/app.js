let lastResults = [];
let isMobileMap = false;
let serverSettings = { capabilities: {}, modes: [] };

function highlightCard(idx) {
    document.querySelectorAll('.result-card').forEach(c => c.classList.remove('active'));
    const card = document.querySelector(`.result-card[data-index="${idx}"]`);
    if (card) {
        card.classList.add('active');
        card.scrollIntoView({ behavior: 'smooth', block: 'nearest' });
    }
}

function setModalVisible(show) {
    const modalEl = document.getElementById('articleModal');
    let backdrop = document.getElementById('modal-backdrop');
    if (show) {
        modalEl.style.display = 'block';
        modalEl.removeAttribute('aria-hidden');
        modalEl.classList.add('show');
        document.body.classList.add('modal-open');
        if (!backdrop) {
            backdrop = document.createElement('div');
            backdrop.id = 'modal-backdrop';
            backdrop.className = 'modal-backdrop fade show';
            document.body.appendChild(backdrop);
        }
    } else {
        if (document.activeElement && modalEl.contains(document.activeElement)) document.activeElement.blur();
        modalEl.classList.remove('show');
        modalEl.style.display = 'none';
        modalEl.setAttribute('aria-hidden', 'true');
        document.body.classList.remove('modal-open');
        backdrop?.remove();
    }
}

async function openArticle(entityId, articleId) {
    if (!entityId && !articleId) return;
    const titleEl = document.getElementById('articleModalTitle');
    const bodyEl = document.getElementById('articleModalBody');
    const paginationEl = document.getElementById('articleModalPagination');

    paginationEl.style.setProperty('display', 'none', 'important');
    if (typeof currentBook !== 'undefined') currentBook = null;

    titleEl.textContent = 'Loading article...';
    bodyEl.innerHTML = '<div class="text-center py-5"><div class="spinner-border text-primary" role="status"></div></div>';
    setModalVisible(true);

    try {
        const url = `/api/article?${entityId ? 'entity_id=' + encodeURIComponent(entityId) : 'article_id=' + encodeURIComponent(articleId)}`;
        const resp = await fetch(url);
        if (!resp.ok) throw new Error('Not found');
        const art = await resp.json();

        titleEl.textContent = art.title || 'Untitled';

        let html = '';
        if (art.sections && art.sections.length > 0) {
            art.sections[0].title = "";
            art.sections.forEach(s => {
                if (s.title) html += `<h5 class="mt-3 border-bottom pb-1">${s.title}</h5>`;
                html += `<p style="white-space: pre-line;">${s.content}</p>`;
            });
        } else {
            html = '<p class="text-muted">No content available for this entry.</p>';
        }
        bodyEl.innerHTML = html;
    } catch (_) {
        titleEl.textContent = 'Error';
        bodyEl.innerHTML = '<div class="alert alert-danger">Could not load article content.</div>';
    }
}

async function executeSearch() {
    const query = document.getElementById('input-query').value.trim();
    const year = document.getElementById('input-year') ? document.getElementById('input-year').value.trim() : '';
    const month = document.getElementById('input-month') ? document.getElementById('input-month').value.trim() : '';
    const day = document.getElementById('input-day') ? document.getElementById('input-day').value.trim() : '';
    const range = document.getElementById('select-range') ? document.getElementById('select-range').value : '0';
    const mode = document.getElementById('select-mode') ? document.getElementById('select-mode').value : '';
    const restrictMap = document.getElementById('select-visible-map') ? document.getElementById('select-visible-map').value === 'true' : false;

    if (!query && !year && !month && !day && !restrictMap) return;

    if (serverSettings.capabilities.map) {
        clearMarkers();
    }

    const countEl = document.getElementById('results-count');
    const metaEl = document.getElementById('results-meta');
    const listEl = document.getElementById('results-list');
    const placeholder = document.getElementById('results-placeholder');

    listEl.innerHTML = '';
    placeholder.style.display = 'block';
    placeholder.innerHTML = '<div class="text-center py-5"><div class="spinner-border text-primary" role="status"></div><div class="mt-2 text-muted small">Searching...</div></div>';
    countEl.textContent = 'Searching...';
    metaEl.textContent = '...';

    const params = new URLSearchParams();
    if (query) params.set('query', query);
    if (year) params.set('year', year);
    if (month) params.set('month', month);
    if (day) params.set('day', day);
    if (range && range !== '0') params.set('range', range);
    if (mode) params.set('mode', mode);
    params.set('limit', '50');

    if (restrictMap && map && serverSettings.capabilities.map) {
        const center = map.getCenter();
        const radius = getMapRadiusKm();
        updateSearchCircle(true, center, radius);
        params.set('latitude', center.lat.toFixed(6));
        params.set('longitude', center.lng.toFixed(6));
        params.set('radius', radius.toString());
    } else if (serverSettings.capabilities.map) {
        updateSearchCircle(false);
    }

    try {
        const t0 = performance.now();
        const resp = await fetch('/api/search?' + params.toString());
        if (!resp.ok) throw new Error('HTTP ' + resp.status);
        const data = await resp.json();
        const elapsed = ((performance.now() - t0) / 1000).toFixed(2);

        lastResults = data || [];
        countEl.textContent = `Found ${lastResults.length} in ${elapsed}s`;
        metaEl.textContent = `${lastResults.length} items`;

        renderResults(lastResults);
        if (serverSettings.capabilities.map) {
            renderMarkers(lastResults);
        }
    } catch (_) {
        countEl.textContent = 'Error during search';
        metaEl.textContent = '0 items';
        placeholder.innerHTML = '<p class="text-danger py-5">An error occurred while fetching results.</p>';
    }
}

function renderResults(items) {
    const listEl = document.getElementById('results-list');
    const placeholder = document.getElementById('results-placeholder');

    listEl.innerHTML = '';
    if (!items || items.length === 0) {
        placeholder.style.display = 'block';
        placeholder.innerHTML = '<p class="text-muted py-5">No results found for your criteria.</p>';
        return;
    }
    placeholder.style.display = 'none';

    items.forEach((item, idx) => {
        const card = document.createElement('div');
        const itemType = item.type || 'L';
        const label = `${itemType}${idx + 1}`;
        card.className = `card result-card type-${itemType} p-2 shadow-sm`;
        card.dataset.index = idx;

        const typeConfigs = {
            'E': { title: 'Event' },
            'T': { title: 'Title match' },
            'L': { title: 'Lexical content match' },
            'S': { title: 'Semantic match' },
            'H': { title: 'Hybrid match' },
            'M': { title: 'Media match' }
        };
        const currentType = typeConfigs[itemType] || { title: 'Item' };
        const tBadge = `<span class="type-badge type-badge-${itemType}" title="${currentType.title}">${label}</span>`;

        let times = Array.isArray(item.times) ? [...item.times] : [];
        if (times.length === 0 && (item.date_begin || item.date_end || item.year)) {
            times.push({
                code: item.code || 585,
                year: item.year || 0,
                date: item.date_begin || item.date_end || (item.year ? String(item.year) : '')
            });
        }

        let places = Array.isArray(item.places) ? [...item.places] : [];
        if (places.length === 0 && typeof item.latitude === 'number' && typeof item.longitude === 'number' && (item.latitude !== 0 || item.longitude !== 0)) {
            places.push({
                code: item.code || 625,
                latitude: item.latitude,
                longitude: item.longitude
            });
        }

        let timeBtnHtml = '';
        let timePopupHtml = '';
        if (serverSettings.capabilities.acta && times.length > 0) {
            timeBtnHtml = `<button type="button" class="btn btn-sm btn-panel-toggle btn-time-toggle" data-target="time-box-${idx}"><i class="bi bi-clock me-1"></i>Time</button>`;
            let timeItemsHtml = '';
            times.forEach(t => {
                const prop = PROPERTIES[t.code] || `Event P${t.code}`;
                const val = t.date || (t.year > 0 ? String(t.year) : `${Math.abs(t.year)} BCE`);
                const y = t.year || '';
                const m = t.month || '';
                const d = t.day || '';
                timeItemsHtml += `
                    <li class="events-list-item">
                        <span class="text-muted">${prop}</span>
                        <button type="button" class="btn-time-link" data-year="${y}" data-month="${m}" data-day="${d}">
                            ${val}
                        </button>
                    </li>
                `;
            });
            timePopupHtml = `
                <div id="time-box-${idx}" class="dropdown-popup-box time-dropdown-box mt-2" style="display: none;">
                    <ol class="events-list mb-0 ps-3">${timeItemsHtml}</ol>
                </div>
            `;
        }

        let spaceBtnHtml = '';
        let spacePopupHtml = '';
        if (serverSettings.capabilities.map && places.length > 0) {
            spaceBtnHtml = `<button type="button" class="btn btn-sm btn-panel-toggle btn-space-toggle" data-target="space-box-${idx}"><i class="bi bi-geo-alt me-1"></i>Space</button>`;
            let spaceItemsHtml = '';
            places.forEach(p => {
                const prop = PROPERTIES[p.code] || `Place P${p.code}`;
                spaceItemsHtml += `
                    <li class="events-list-item">
                        <span class="text-muted">${prop}</span>
                        <button type="button" class="btn-coord-link" data-lat="${p.latitude}" data-lon="${p.longitude}">
                            ${p.latitude.toFixed(4)}, ${p.longitude.toFixed(4)}
                        </button>
                    </li>
                `;
            });
            spacePopupHtml = `
                <div id="space-box-${idx}" class="dropdown-popup-box space-dropdown-box mt-2" style="display: none;">
                    <ol class="events-list mb-0 ps-3">${spaceItemsHtml}</ol>
                </div>
            `;
        }

        let media = Array.isArray(item.media) ? item.media : [];
        const mediaByMode = {};
        media.forEach(m => {
            const mode = (m.mode || 'media').toLowerCase();
            if (!mediaByMode[mode]) mediaByMode[mode] = [];
            mediaByMode[mode].push(m);
        });

        let mediaBtnHtml = '';
        let mediaPopupHtml = '';
        const modeKeys = Object.keys(mediaByMode).sort();
        if (modeKeys.length > 0) {
            const targetId = `media-box-${idx}`;
            mediaBtnHtml = `<button type="button" class="btn btn-sm btn-panel-toggle btn-media-toggle" data-target="${targetId}"><i class="bi bi-folder me-1"></i>Media</button>`;

            let modesListHtml = '';
            modeKeys.forEach(mode => {
                const list = mediaByMode[mode];
                const modeLabel = mode.charAt(0).toUpperCase() + mode.slice(1);
                let itemsHtml = '';
                list.forEach(m => {
                    const title = m.title || 'Untitled';
                    const safeTitle = title.replace(/"/g, '&quot;');
                    const langBadge = m.language ? `<span class="badge bg-secondary text-uppercase flex-shrink-0 ms-2">${m.language}</span>` : '';
                    itemsHtml += `
                        <button type="button" class="list-group-item list-group-item-action btn-title-link d-flex justify-content-between align-items-center py-1 px-2 text-start" data-id="${m.id}" data-mode="${m.mode}" data-length="${m.length || 0}" data-title="${safeTitle}">
                            <span class="text-truncate me-2 small">${title}</span>
                            ${langBadge}
                        </button>
                    `;
                });
                modesListHtml += `
                    <li class="mb-2">
                        <div class="fw-semibold text-muted small text-capitalize mb-1">${modeLabel}</div>
                        <div class="list-group">
                            ${itemsHtml}
                        </div>
                    </li>
                `;
            });

            mediaPopupHtml = `
                <div id="${targetId}" class="dropdown-popup-box media-dropdown-box mt-2" style="display: none;">
                    <ul class="mb-0 ps-3">
                        ${modesListHtml}
                    </ul>
                </div>
            `;
        }

        const canRead = ((itemType !== 'E' && itemType !== 'T' && itemType !== 'M') || Boolean(item.article_id));
        const readBtnHtml = canRead ? `<button class="btn btn-sm btn-outline-primary py-0 px-2 btn-read" style="font-size: 0.78rem;"><i class="bi bi-book me-1"></i>Article</button>` : '';

        card.innerHTML = `
            <div class="d-flex justify-content-between align-items-start mb-1">
                <div class="fw-bold text-truncate me-2" title="${item.title || 'Untitled'}">${item.title || 'Untitled'}</div>
                <div>${tBadge}</div>
            </div>
            <div class="text-muted small mb-2 text-truncate-2" style="font-size: 0.85rem;">
                ${item.snippet || item.text || ''}
            </div>
            <div class="d-flex justify-content-between align-items-center mt-auto pt-1">
                <div class="d-flex align-items-center flex-wrap gap-1">
                    ${timeBtnHtml}
                    ${spaceBtnHtml}
                    ${mediaBtnHtml}
                </div>
                ${readBtnHtml}
            </div>
            ${timePopupHtml}
            ${spacePopupHtml}
            ${mediaPopupHtml}
        `;

        card.addEventListener('click', (ev) => {
            const timeToggle = ev.target.closest('.btn-time-toggle');
            if (timeToggle) {
                ev.stopPropagation();
                const targetId = timeToggle.getAttribute('data-target');
                const box = document.getElementById(targetId);
                card.querySelectorAll('.dropdown-popup-box').forEach(b => {
                    if (b.id !== targetId) b.style.display = 'none';
                });
                card.querySelectorAll('.btn-panel-toggle').forEach(btn => {
                    if (btn !== timeToggle) btn.classList.remove('active');
                });
                if (box) {
                    const willShow = box.style.display === 'none';
                    box.style.display = willShow ? 'block' : 'none';
                    timeToggle.classList.toggle('active', willShow);
                }
                return;
            }

            const spaceToggle = ev.target.closest('.btn-space-toggle');
            if (spaceToggle) {
                ev.stopPropagation();
                const targetId = spaceToggle.getAttribute('data-target');
                const box = document.getElementById(targetId);
                card.querySelectorAll('.dropdown-popup-box').forEach(b => {
                    if (b.id !== targetId) b.style.display = 'none';
                });
                card.querySelectorAll('.btn-panel-toggle').forEach(btn => {
                    if (btn !== spaceToggle) btn.classList.remove('active');
                });
                if (box) {
                    const willShow = box.style.display === 'none';
                    box.style.display = willShow ? 'block' : 'none';
                    spaceToggle.classList.toggle('active', willShow);
                }
                return;
            }

            const mediaToggle = ev.target.closest('.btn-media-toggle');
            if (mediaToggle) {
                ev.stopPropagation();
                const targetId = mediaToggle.getAttribute('data-target');
                const box = document.getElementById(targetId);
                card.querySelectorAll('.dropdown-popup-box').forEach(b => {
                    if (b.id !== targetId) b.style.display = 'none';
                });
                card.querySelectorAll('.btn-panel-toggle').forEach(btn => {
                    if (btn !== mediaToggle) btn.classList.remove('active');
                });
                if (box) {
                    const willShow = box.style.display === 'none';
                    box.style.display = willShow ? 'block' : 'none';
                    mediaToggle.classList.toggle('active', willShow);
                }
                return;
            }

            const titleLink = ev.target.closest('.btn-title-link');
            if (titleLink) {
                ev.stopPropagation();
                const mediaId = titleLink.getAttribute('data-id');
                const mode = (titleLink.getAttribute('data-mode') || '').toLowerCase();
                const length = parseInt(titleLink.getAttribute('data-length') || '0', 10);
                const title = titleLink.getAttribute('data-title');
                if (mode === 'score') {
                    openScore(mediaId, title);
                } else if (mode === 'image') {
                    openImage(mediaId, title);
                } else {
                    openBook(mediaId, title, length);
                }
                return;
            }

            const timeLink = ev.target.closest('.btn-time-link');
            if (timeLink) {
                ev.stopPropagation();
                const y = timeLink.getAttribute('data-year');
                const m = timeLink.getAttribute('data-month');
                const d = timeLink.getAttribute('data-day');
                const yrInput = document.getElementById('input-year');
                const moInput = document.getElementById('input-month');
                const dayInput = document.getElementById('input-day');
                if (yrInput) yrInput.value = (y && y !== '0') ? y : '';
                if (moInput) moInput.value = (m && m !== '0') ? m : '';
                if (dayInput) dayInput.value = (d && d !== '0') ? d : '';
                return;
            }

            const coordBtn = ev.target.closest('.btn-coord-link');
            if (coordBtn) {
                ev.stopPropagation();
                const lat = parseFloat(coordBtn.getAttribute('data-lat'));
                const lon = parseFloat(coordBtn.getAttribute('data-lon'));
                if (!isNaN(lat) && !isNaN(lon) && map) {
                    map.flyTo({ center: [lon, lat], zoom: Math.max(map.getZoom(), 10) });
                }
                return;
            }

            if (ev.target.closest('.dropdown-popup-box')) {
                ev.stopPropagation();
                return;
            }

            if (ev.target.classList.contains('btn-read')) {
                ev.stopPropagation();
                openArticle(item.entity_id, item.article_id);
                return;
            }

            highlightCard(idx);
            if (serverSettings.capabilities.map) {
                flyToMarker(idx);
            }
        });

        if (serverSettings.capabilities.map) {
            card.addEventListener('mouseenter', () => highlightMarker(idx));
            card.addEventListener('mouseleave', () => unhighlightMarker(idx));
        }
        listEl.appendChild(card);
    });
}

async function loadSettingsAndInit() {
    try {
        const resp = await fetch('/api/settings');
        if (resp.ok) {
            serverSettings = await resp.json();
        }
    } catch (_) {}

    const caps = serverSettings.capabilities || {};
    const modes = serverSettings.modes || [];

    const modeSelect = document.getElementById('select-mode');
    if (modeSelect) {
        modeSelect.innerHTML = '';
        modes.forEach(m => {
            const opt = document.createElement('option');
            opt.value = m;
            opt.textContent = m.charAt(0).toUpperCase() + m.slice(1);
            modeSelect.appendChild(opt);
        });
        if (modes.length <= 1) {
            const col = document.getElementById('filter-mode-col');
            if (col && modes.length === 0) col.style.display = 'none';
        }
    }

    if (!caps.acta) {
        const timeRow = document.getElementById('filter-time-row');
        if (timeRow) timeRow.style.display = 'none';
        const rangeCol = document.getElementById('filter-range-col');
        if (rangeCol) rangeCol.style.display = 'none';
    }

    if (!caps.elevation) {
        document.getElementById('layer-toggle-contours')?.closest('.d-flex.justify-content-between')?.style.setProperty('display', 'none', 'important');
        document.getElementById('layer-toggle-elevation')?.closest('.d-flex.justify-content-between')?.style.setProperty('display', 'none', 'important');
    }

    if (!caps.map) {
        const mainContainer = document.getElementById('main-container');
        if (mainContainer) mainContainer.classList.add('no-map');

        const mobileToggle = document.getElementById('mobile-toggle-btn');
        if (mobileToggle) mobileToggle.style.display = 'none';
    } else {
        initMap();

        if (caps.elevation) {
            document.getElementById('layer-toggle-contours')?.addEventListener('change', (e) => {
                setContoursVisible(e.target.checked);
            });

            document.getElementById('layer-toggle-elevation')?.addEventListener('change', (e) => {
                setElevationVisible(e.target.checked);
            });
        }

        document.getElementById('layer-toggle-buildings')?.addEventListener('change', (e) => {
            setBuildingsVisible(e.target.checked);
        });

        document.getElementById('layer-toggle-pois')?.addEventListener('change', (e) => {
            setPoisVisible(e.target.checked);
        });

        document.getElementById('layer-toggle-roads')?.addEventListener('change', (e) => {
            setRoadsVisible(e.target.checked);
        });

        const closeLayerModal = () => setLayerModalVisible(false);
        document.getElementById('btn-layer-modal-close')?.addEventListener('click', closeLayerModal);
        document.getElementById('btn-layer-modal-close-x')?.addEventListener('click', closeLayerModal);
        document.getElementById('layerModal')?.addEventListener('click', (e) => {
            if (e.target.id === 'layerModal') closeLayerModal();
        });

        if (caps.acta) {
            document.getElementById('select-visible-map')?.addEventListener('change', (e) => {
                if (e.target.value === 'true' && map) {
                    updateSearchCircle(true, map.getCenter(), getMapRadiusKm());
                } else {
                    updateSearchCircle(false);
                }
            });
        }
    }

    if (!caps.map || !caps.acta) {
        const mapCol = document.getElementById('filter-map-col');
        if (mapCol) mapCol.style.display = 'none';
        const selectMap = document.getElementById('select-visible-map');
        if (selectMap) selectMap.value = 'false';
    }

    const modeCol = document.getElementById('filter-mode-col');
    const rangeCol = document.getElementById('filter-range-col');
    const mapCol = document.getElementById('filter-map-col');
    const visibleCols = [rangeCol, modeCol, mapCol].filter(c => c && c.style.display !== 'none');
    if (visibleCols.length === 1) {
        visibleCols[0].className = 'col-12';
    } else if (visibleCols.length === 2) {
        visibleCols.forEach(c => c.className = 'col-6');
    } else if (visibleCols.length === 3) {
        visibleCols.forEach(c => c.className = 'col-4');
    }
}

document.addEventListener('DOMContentLoaded', () => {
    loadSettingsAndInit();

    document.getElementById('app-header').addEventListener('click', (e) => {
        if (!e.target.closest('#mobile-toggle-btn')) window.location.reload();
    });

    document.getElementById('btn-search').addEventListener('click', executeSearch);

    ['input-query', 'input-year', 'input-month', 'input-day'].forEach(id => {
        const el = document.getElementById(id);
        if (el) {
            el.addEventListener('keydown', (e) => {
                if (e.key === 'Enter') executeSearch();
            });
        }
    });

    const closeModal = () => setModalVisible(false);
    document.getElementById('btn-modal-close').addEventListener('click', closeModal);
    document.getElementById('btn-modal-close-x').addEventListener('click', closeModal);
    document.getElementById('articleModal').addEventListener('click', (e) => {
        if (e.target.id === 'articleModal') closeModal();
    });

    const mobileBtn = document.getElementById('mobile-toggle-btn');
    mobileBtn.addEventListener('click', () => {
        const sidebar = document.getElementById('sidebar');
        isMobileMap = !isMobileMap;
        sidebar.classList.toggle('mobile-hidden', isMobileMap);
        mobileBtn.innerHTML = isMobileMap ? '<i class="bi bi-list-ul"></i> List' : '<i class="bi bi-map"></i> Map';
        if (isMobileMap && map) map.resize();
    });
});
