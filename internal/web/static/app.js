const state = {
  lang: localStorage.getItem("syno_lang") || "ar",
  theme: localStorage.getItem("syno_theme") || "auto",
  view: "overview",
  servers: [],
  tasks: [],
  jobs: [],
  jobFilter: "all",
  recoveryDBs: [],
  recSearch: "",
  selectedRec: null,
  restoreContext: null,
  currentJobId: null,
  currentJobRawLogs: "",
  currentJobStartedAt: null,
  jobTimer: null,
  elapsedTimer: null,
  activeJobId: null,
  taskServerDBs: [],
  taskSourceHasEncKey: false,
  taskSourceName: "",
  updateTimer: null,
  updateArch: "",
  lastCheck: null,
  stagedSPKReady: false,
};

const $ = (sel) => document.querySelector(sel);
const $$ = (sel) => [...document.querySelectorAll(sel)];
const t = (key) => (window.SYNO_I18N[state.lang] && window.SYNO_I18N[state.lang][key]) || key;

function esc(s) {
  return String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
}

function fmtBytes(n) {
  n = Number(n || 0);
  if (n <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
  return `${n.toFixed(i === 0 ? 0 : 2)} ${units[i]}`;
}

function fmtSpeed(bps) {
  bps = Number(bps || 0);
  if (bps <= 0) return "—";
  return `${fmtBytes(bps)}/s`;
}

function fmtDate(iso) {
  if (!iso) return "—";
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  return d.toLocaleString(state.lang === "ar" ? "ar-EG" : "en-US", {
    year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit",
  });
}

function fmtLocalTime(iso) {
  if (!iso) return "";
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  return d.toLocaleTimeString("en-GB", { hour12: false, hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function fmtDuration(startISO, endISO) {
  if (!startISO) return "00:00";
  const start = new Date(startISO).getTime();
  const end = endISO ? new Date(endISO).getTime() : Date.now();
  if (isNaN(start) || isNaN(end) || end < start) return "00:00";
  const secs = Math.floor((end - start) / 1000);
  const h = Math.floor(secs / 3600);
  const m = Math.floor((secs % 3600) / 60);
  const s = secs % 60;
  const pad = (v) => String(v).padStart(2, "0");
  return h > 0 ? `${pad(h)}:${pad(m)}:${pad(s)}` : `${pad(m)}:${pad(s)}`;
}

function showToast(msg, isErr = false) {
  const bar = $("#toast-bar");
  bar.textContent = msg;
  bar.classList.toggle("err", isErr);
  bar.hidden = false;
  clearTimeout(showToast._t);
  showToast._t = setTimeout(() => { bar.hidden = true; }, 4500);
}

async function api(url, opts = {}) {
  const res = await fetch(url, {
    headers: { "Content-Type": "application/json", ...(opts.headers || {}) },
    ...opts,
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data;
}

const VIEW_ICONS = {
  overview: `<svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.9"><rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/></svg>`,
  servers: `<svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.9"><rect x="3" y="4" width="18" height="6" rx="1.5"/><rect x="3" y="14" width="18" height="6" rx="1.5"/><circle cx="7" cy="7" r="1" fill="currentColor"/><circle cx="7" cy="17" r="1" fill="currentColor"/></svg>`,
  tasks: `<svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.9"><path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z"/><path d="M9 12l2 2 4-4"/></svg>`,
  recovery: `<svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.9"><path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/><path d="M12 7v5l3 2"/></svg>`,
  activity: `<svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.9"><polyline points="22 12 18 12 15 21 9 3 6 12 2 12"/></svg>`,
  settings: `<svg viewBox="0 0 24 24" width="20" height="20" fill="none" stroke="currentColor" stroke-width="1.9"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 0 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 0 1-4 0v-.09a1.65 1.65 0 0 0-1-1.51 1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 0 1-2.83-2.83l.06-.06a1.65 1.65 0 0 0 .33-1.82 1.65 1.65 0 0 0-1.51-1H3a2 2 0 0 1 0-4h.09a1.65 1.65 0 0 0 1.51-1 1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 0 1 2.83-2.83l.06.06a1.65 1.65 0 0 0 1.82.33h.09a1.65 1.65 0 0 0 1-1.51V3a2 2 0 0 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 0 1 2.83 2.83l-.06.06a1.65 1.65 0 0 0-.33 1.82v.09a1.65 1.65 0 0 0 1.51 1H21a2 2 0 0 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>`,
};

function applyLang() {
  document.documentElement.lang = state.lang;
  document.documentElement.dir = state.lang === "ar" ? "rtl" : "ltr";
  $("#btn-lang").textContent = state.lang === "ar" ? "English" : "العربية";
  $$("[data-i18n]").forEach((el) => {
    const k = el.getAttribute("data-i18n");
    if (k) el.textContent = t(k);
  });
  const navTitleKey = {
    overview: "nav_overview", servers: "nav_servers", tasks: "nav_tasks",
    recovery: "nav_recovery", activity: "nav_activity", settings: "nav_settings",
  }[state.view];
  if (navTitleKey) $("#page-title").textContent = t(navTitleKey);
  const subKey = {
    overview: "overview_sub", servers: "servers_desc", tasks: "tasks_desc",
    recovery: "rec_select_prompt", activity: "activity_desc", settings: "set_storage_title",
  }[state.view];
  if (subKey) $("#page-subtitle").textContent = t(subKey);
  if (VIEW_ICONS[state.view]) $("#page-icon").innerHTML = VIEW_ICONS[state.view];
  const recSearch = $("#rec-search-input");
  if (recSearch) recSearch.placeholder = state.lang === "ar" ? "بحث باسم القاعدة أو السيرفر..." : "Search database or server...";
  const dlgTask = $("#dlg-task");
  if (dlgTask && dlgTask.open) {
    const isEdit = !!$("#tsk-id").value;
    const isClone = !isEdit && !!$("#tsk-source-id").value;
    $("#dlg-task-title").textContent = isClone ? t("dlg_task_clone_title") : isEdit ? t("dlg_task_edit_title") : t("dlg_task_title");
    $("#btn-submit-task").textContent = isClone ? t("btn_save_cloned_task") : t("btn_save_task");
    if (isClone && state.taskSourceName) {
      $("#tsk-clone-banner").textContent = state.lang === "ar"
        ? `تم نسخ الإعدادات من المهمة "${state.taskSourceName}" — عدّل الاسم أو الإعدادات ثم اضغط "${t("btn_save_cloned_task")}".`
        : `Settings copied from "${state.taskSourceName}" — adjust the name or options, then click "${t("btn_save_cloned_task")}".`;
    }
    syncTaskFormState();
  }
  if (typeof syncUpdateIndicators === "function") syncUpdateIndicators(state.lastCheck);
  updateThemeButton();
}

function applyTheme() {
  if (state.theme === "light" || state.theme === "dark") {
    document.documentElement.setAttribute("data-theme", state.theme);
  } else {
    document.documentElement.removeAttribute("data-theme");
  }
  updateThemeButton();
}

function updateThemeButton() {
  const lbl = $("#theme-label");
  if (!lbl) return;
  lbl.textContent = state.theme === "dark" ? t("theme_dark") : state.theme === "light" ? t("theme_light") : t("theme_auto");
  const icon = $("#theme-icon");
  if (icon) {
    if (state.theme === "dark") {
      icon.innerHTML = `<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/>`;
    } else if (state.theme === "light") {
      icon.innerHTML = `<circle cx="12" cy="12" r="4"/><path d="M12 2v2m0 16v2M4.93 4.93l1.41 1.41m11.32 11.32l1.41 1.41M2 12h2m16 0h2M4.93 19.07l1.41-1.41m11.32-11.32l1.41-1.41"/>`;
    } else {
      icon.innerHTML = `<circle cx="12" cy="12" r="9"/><path d="M12 3v18"/>`;
    }
  }
}

function setView(view) {
  state.view = view;
  $$(".nav-item").forEach((b) => {
    const active = b.dataset.view === view;
    b.classList.toggle("active", active);
    if (active) b.setAttribute("aria-current", "page");
    else b.removeAttribute("aria-current");
  });
  $$(".view").forEach((v) => v.classList.toggle("active", v.id === `view-${view}`));
  applyLang();
  refreshCurrentView();
}

async function refreshCurrentView() {
  try {
    if (state.view === "overview") await loadOverview();
    else if (state.view === "servers") await loadServers();
    else if (state.view === "tasks") await loadTasks();
    else if (state.view === "recovery") await loadRecoveryDBs();
    else if (state.view === "activity") await loadJobs();
    else if (state.view === "settings") await loadSettings();
  } catch (err) {
    showToast(err.message, true);
  }
}

function statusBadge(st) {
  const s = String(st || "").toLowerCase();
  let cls = "st-idle";
  if (s === "online" || s === "completed") cls = "st-ok";
  else if (s === "warning") cls = "st-warn";
  else if (s === "error" || s === "failed") cls = "st-err";
  else if (s === "running") cls = "st-run";
  return `<span class="status ${cls}">${esc(st || "—")}</span>`;
}

function verifyBadge(status, pct) {
  const s = String(status || "").toLowerCase();
  if (s === "passed") return `<span class="badge badge-verify">VERIFIED</span>`;
  if (s === "running") return `<span class="badge badge-verify">${pct || 0}%</span>`;
  if (s === "failed") return `<span class="badge badge-err">FAILED</span>`;
  if (s === "skipped") return `<span class="badge badge-neutral">SKIP</span>`;
  if (s === "pending") return `<span class="badge badge-neutral">…</span>`;
  return `<span class="badge badge-neutral">—</span>`;
}

function modeLabel(mode) {
  if (mode === "esxi_guest") return `<span class="badge badge-brand">ESXi / VMware Tools</span>`;
  if (mode === "demo_lab") return `<span class="badge badge-warn">Demo Lab VM</span>`;
  return `<span class="badge badge-neutral">Direct (SQL + SMB)</span>`;
}

function updateGlobalIndicators(activeCount, activeJob, backupRoot, diskFree, diskTotal) {
  const badge = $("#active-jobs-badge");
  badge.hidden = !activeCount;
  badge.textContent = activeCount;

  const pill = $("#global-live-pill");
  if (activeJob && activeJob.status === "running") {
    state.activeJobId = activeJob.id;
    $("#global-live-text").textContent = `${activeJob.database_name || activeJob.job_type} (${activeJob.backup_type || ""})`;
    $("#global-live-pct").textContent = `${activeJob.progress_pct || 0}%`;
    pill.hidden = false;
  } else {
    state.activeJobId = null;
    pill.hidden = true;
  }

  if (backupRoot) {
    $("#sb-backup-root").textContent = backupRoot;
    $("#sb-backup-root").title = backupRoot;
  }
  if (diskTotal > 0) {
    state.lastDiskFree = diskFree;
    state.lastDiskTotal = diskTotal;
  }
  const df = state.lastDiskFree || diskFree;
  const dt = state.lastDiskTotal || diskTotal;
  if (dt > 0) {
    const usedPct = Math.min(100, Math.max(0, Math.round(((dt - df) / dt) * 100)));
    $("#sb-disk-progress").value = usedPct;
    $("#sb-disk-free").textContent = state.lang === "ar" ? `${fmtBytes(df)} متاح` : `${fmtBytes(df)} free`;
    $("#sb-disk-pct").textContent = `${usedPct}%`;
  }
}

// ---------- Overview ----------
async function loadOverview() {
  const d = await api("/api/overview");
  state.servers = d.servers || [];
  $("#app-version").textContent = `v${d.version}`;
  $("#m-servers").textContent = d.servers_count;
  $("#m-tasks-sub").textContent = state.lang === "ar"
    ? `${d.tasks_count} ${d.tasks_count === 1 ? "مهمة حماية" : "مهام حماية"}`
    : `${d.tasks_count} ${d.tasks_count === 1 ? "policy" : "policies"}`;
  $("#m-dbs").textContent = d.databases_count;
  $("#m-points-sub").textContent = `${d.restore_points} ${state.lang === "ar" ? "نقطة استرجاع" : "restore points"}`;
  $("#m-stored").textContent = fmtBytes(d.stored_bytes);
  if (d.source_bytes > 0) {
    const pct = Math.max(0, Math.round((1 - d.stored_bytes / d.source_bytes) * 100));
    $("#m-savings-bar").value = pct;
    $("#m-ratio-sub").textContent = `${state.lang === "ar" ? "توفير الضغط" : "Compression savings"}: ${pct}%`;
  } else {
    $("#m-savings-bar").value = 0;
    $("#m-ratio-sub").textContent = "—";
  }
  if (d.disk_total_bytes > 0) {
    const usedPct = Math.min(100, Math.max(0, Math.round(((d.disk_total_bytes - d.disk_free_bytes) / d.disk_total_bytes) * 100)));
    $("#m-disk-free").textContent = fmtBytes(d.disk_free_bytes);
    $("#m-disk-bar").value = usedPct;
  } else {
    $("#m-disk-free").textContent = "—";
    $("#m-disk-bar").value = 0;
  }
  $("#m-backup-root").textContent = d.backup_root || "—";

  $("#overview-empty-banner").hidden = d.servers_count > 0;
  $("#ov-running-label").textContent = d.active_jobs > 0
    ? (state.lang === "ar" ? `${d.active_jobs} عملية قيد التنفيذ الآن` : `${d.active_jobs} active job(s) running`)
    : "";
  updateGlobalIndicators(d.active_jobs, d.active_job, d.backup_root, d.disk_free_bytes, d.disk_total_bytes);

  const daily = d.daily_stats || [];
  const maxTotal = Math.max(1, ...daily.map((x) => x.success + x.failed));
  $("#chart-7d").innerHTML = daily.map((x) => {
    const okH = Math.round((x.success / maxTotal) * 100);
    const fH = Math.round((x.failed / maxTotal) * 100);
    return `<div class="bar-col" title="${x.date}: ${x.success} OK / ${x.failed} Fail">
      <div class="bar-stack">
        <div class="bar-seg-fail" style="height:${fH}%"></div>
        <div class="bar-seg-ok" style="height:${okH}%"></div>
      </div>
      <span class="bar-label">${x.date.slice(5)}</span>
    </div>`;
  }).join("");

  const vb = Object.entries(d.version_breakdown || {});
  $("#version-list").innerHTML = vb.length
    ? vb.map(([ver, cnt]) => `<div class="ver-row"><strong>${esc(ver)}</strong><span class="badge badge-brand tabular">${cnt}</span></div>`).join("")
    : `<p class="muted">${t("no_data")}</p>`;

  renderJobsRows("#ov-jobs-tbody", d.recent_jobs || [], false);
}

// ---------- Servers (Appliance Cards) ----------
async function loadServers() {
  const d = await api("/api/servers");
  state.servers = d.servers || [];
  const grid = $("#servers-grid");
  if (!state.servers.length) {
    grid.innerHTML = `<div class="empty-state"><p>${t("no_data")}</p></div>`;
    return;
  }
  const modeText = (m) => (m === "esxi_guest" ? "ESXi / VMware Tools" : m === "demo_lab" ? "Demo Lab VM" : "Direct (SQL + SMB)");
  grid.innerHTML = `<table class="data-table">
    <thead><tr>
      <th>${t("col_name")}</th>
      <th>${t("col_status")}</th>
      <th>${t("col_sql_ver")}</th>
      <th>${t("col_mode")}</th>
      <th>${t("col_actions")}</th>
    </tr></thead>
    <tbody>${state.servers.map((s) => `
    <tr>
      <td>
        <div class="cell-title">${esc(s.name)}</div>
        <div class="cell-sub path-mono">${esc(s.vm_name || s.host || s.esxi_host || "—")}</div>
      </td>
      <td>
        ${statusBadge(s.status)}
        ${s.last_error ? `<div class="cell-err" title="${esc(s.last_error)}">${esc(s.last_error)}</div>` : ""}
      </td>
      <td>
        <div class="cell-title">${esc(s.sql_version_name || "SQL Server")}</div>
        <div class="cell-sub">${esc(s.sql_edition || "—")} ${s.sql_build ? `· ${esc(s.sql_build)}` : ""} · <span class="tabular">${s.database_count} DB</span></div>
      </td>
      <td>
        <div class="cell-title">${modeText(s.connection_mode)}</div>
        <div class="cell-sub path-mono">${esc(s.transfer_method)} · ${s.sql_port || 1433}</div>
      </td>
      <td>
        <div class="row-actions">
          <button type="button" class="btn btn-secondary btn-sm" data-act="sync" data-id="${s.id}">${t("sync")}</button>
          <button type="button" class="btn btn-secondary btn-sm" data-act="edit-srv" data-id="${s.id}">${t("edit")}</button>
          <button type="button" class="btn btn-danger btn-sm" data-act="del-srv" data-id="${s.id}">${t("del")}</button>
        </div>
      </td>
    </tr>`).join("")}</tbody></table>`;
}

function openServerDialog(existing = null) {
  $("#form-server").reset();
  $("#srv-id").value = existing ? existing.id : "";
  $("#dlg-server-title").textContent = existing ? t("dlg_server_edit_title") : t("dlg_server_title");
  $("#srv-edit-pass-hint").hidden = !existing;
  $("#srv-test-result").hidden = true;
  $("#srv-vm-select").innerHTML = `<option value="">—</option>`;
  $("#srv-vm-manual-toggle").checked = false;
  $("#srv-vm-name").value = "";

  if (existing) {
    const mode = existing.connection_mode === "esxi_guest" ? "esxi_guest" : "direct_network";
    const radio = document.querySelector(`input[name="connection_mode"][value="${mode}"]`);
    if (radio) radio.checked = true;
    $("#srv-name").value = existing.name || "";
    $("#srv-host").value = existing.host || "";
    $("#srv-sql-port").value = existing.sql_port || 1433;
    $("#srv-sql-instance").value = existing.sql_instance || "";
    $("#srv-sql-auth").value = existing.sql_auth_type || "sql";
    $("#srv-sql-user").value = existing.sql_user || "";
    $("#srv-trust-cert").checked = existing.trust_cert !== false;
    $("#srv-transfer-method").value = existing.transfer_method === "unc_push" ? "unc_push" : "smb_pull";
    $("#srv-smb-share").value = existing.smb_share || "";
    $("#srv-smb-user").value = existing.smb_user || "";
    $("#srv-unc-path").value = existing.unc_path || "";
    $("#srv-staging-path").value = existing.staging_path || "";
    $("#srv-esxi-host").value = existing.esxi_host || "";
    $("#srv-esxi-user").value = existing.esxi_user || "";
    $("#srv-esxi-insecure").checked = existing.esxi_insecure !== false;
    $("#srv-guest-user").value = existing.guest_user || "";
    if (existing.vm_name || existing.vm_moref) {
      $("#srv-vm-select").innerHTML = `<option value="${esc(existing.vm_moref || "")}" data-name="${esc(existing.vm_name || "")}" selected>${esc(existing.vm_name || existing.vm_moref)}</option>`;
      $("#srv-vm-name").value = existing.vm_name || "";
    }
  }
  updateServerModeUI();
  $("#dlg-server").showModal();
}

function updateServerModeUI() {
  const mode = document.querySelector('input[name="connection_mode"]:checked')?.value || "direct_network";
  const isESXi = mode === "esxi_guest";
  $("#field-srv-host").hidden = isESXi;
  $("#section-esxi").hidden = !isESXi;
  $("#section-direct-transfer").hidden = isESXi;
  const tm = $("#srv-transfer-method").value;
  $("#smb-fields").hidden = tm !== "smb_pull";
  $("#unc-fields").hidden = tm !== "unc_push";
  $("#field-srv-vm-manual").hidden = !isESXi || !$("#srv-vm-manual-toggle").checked;
  $("#srv-test-result").hidden = true;
}

function collectServerPayload() {
  const mode = document.querySelector('input[name="connection_mode"]:checked')?.value || "direct_network";
  const isESXi = mode === "esxi_guest";
  const manualVM = isESXi && $("#srv-vm-manual-toggle").checked;
  const selVM = $("#srv-vm-select");
  return {
    server_id: $("#srv-id").value || "",
    name: $("#srv-name").value.trim(),
    connection_mode: mode,
    host: isESXi ? "" : $("#srv-host").value.trim(),
    sql_port: Number($("#srv-sql-port").value || 1433),
    sql_instance: $("#srv-sql-instance").value.trim(),
    sql_auth_type: $("#srv-sql-auth").value,
    sql_user: $("#srv-sql-user").value.trim(),
    sql_password: $("#srv-sql-pass").value,
    trust_cert: $("#srv-trust-cert").checked,
    transfer_method: isESXi ? "esxi_tools" : $("#srv-transfer-method").value,
    smb_share: $("#srv-smb-share").value.trim(),
    smb_user: $("#srv-smb-user").value.trim(),
    smb_password: $("#srv-smb-pass").value,
    unc_path: $("#srv-unc-path").value.trim(),
    staging_path: $("#srv-staging-path").value.trim(),
    esxi_host: $("#srv-esxi-host").value.trim(),
    esxi_user: $("#srv-esxi-user").value.trim(),
    esxi_password: $("#srv-esxi-pass").value,
    esxi_insecure: $("#srv-esxi-insecure").checked,
    vm_moref: manualVM ? "" : (selVM.value || ""),
    vm_name: manualVM ? $("#srv-vm-name").value.trim() : (selVM.selectedOptions[0]?.dataset?.name || ""),
    guest_user: $("#srv-guest-user").value.trim(),
    guest_password: $("#srv-guest-pass").value,
  };
}

function dayLabel(dayIdx) {
  const shortEn = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
  const shortAr = ["الأحد", "الإثنين", "الثلاثاء", "الأربعاء", "الخميس", "الجمعة", "السبت"];
  const i = Math.max(0, Math.min(6, Number(dayIdx) || 0));
  return state.lang === "ar" ? shortAr[i] : shortEn[i];
}

function buildUniqueCloneName(rawName) {
  const base = String(rawName || "").trim();
  const stem = base.replace(/(?:\s*-\s*نسخة(?:\s+\d+)?|\s*\(Copy(?:\s+\d+)?\))$/i, "").trim() || base;
  const used = new Set((state.tasks || []).map((tk) => String(tk.name || "").trim().toLowerCase()));
  const suffix = state.lang === "ar" ? " - نسخة" : " (Copy)";
  let candidate = `${stem}${suffix}`;
  if (!used.has(candidate.toLowerCase())) return candidate;
  for (let i = 2; i < 1000; i++) {
    candidate = `${stem}${suffix} ${i}`;
    if (!used.has(candidate.toLowerCase())) return candidate;
  }
  return `${stem}${suffix} ${Date.now()}`;
}

// ---------- Tasks (Protection Policy Table) ----------
async function loadTasks() {
  const [td, sd] = await Promise.all([api("/api/tasks"), api("/api/servers")]);
  state.tasks = td.tasks || [];
  state.servers = sd.servers || [];
  const grid = $("#tasks-grid");
  if (!state.tasks.length) {
    grid.innerHTML = `<div class="empty-state"><p>${t("no_data")}</p></div>`;
    return;
  }
  const rows = state.tasks.map((tk) => {
    const dbChips = tk.database_selection === "all_user"
      ? `<span class="badge badge-brand">ALL USER DBs</span>`
      : (tk.selected_databases || []).map((db) => `<span class="badge">${esc(db)}</span>`).join("");
    const opts = [
      tk.verify_only ? `<span class="badge badge-verify">VERIFYONLY</span>` : "",
      tk.checksum ? `<span class="badge badge-neutral">CHECKSUM</span>` : "",
      tk.compression_mode !== "none" ? `<span class="badge badge-neutral">${esc(tk.compression_mode.toUpperCase())}</span>` : `<span class="badge badge-neutral">NO_COMP</span>`,
      tk.encryption_enabled ? `<span class="badge badge-warn">AES-256</span>` : "",
      tk.copy_only ? `<span class="badge badge-neutral">COPY_ONLY</span>` : "",
    ].filter(Boolean).join("");
    const ret = tk.retention_mode === "gfs"
      ? `GFS ${tk.retention_daily}D / ${tk.retention_weekly}W / ${tk.retention_monthly}M`
      : `Keep ${tk.retention_chains} chains`;

    const fullMode = tk.full_schedule?.mode || "daily";
    let fullVal = "Manual";
    if (fullMode === "daily") fullVal = `Daily ${tk.full_schedule?.time || ""}`;
    else if (fullMode === "weekly") {
      const wd = tk.full_schedule?.days?.length ? tk.full_schedule.days[0] : 5;
      fullVal = `Weekly (${dayLabel(wd)}) ${tk.full_schedule?.time || ""}`;
    }
    const diffVal = tk.diff_enabled ? `Every ${Math.round((tk.diff_schedule?.interval_minutes || 360) / 60)}h` : "Off";
    const logVal = tk.log_enabled ? `Every ${tk.log_schedule?.interval_minutes || 30}m` : "Off";
    const slot = (name, val, last, on) => `<div class="sched-line ${on ? "" : "off"}"><b>${name}</b><span>${esc(val)}</span><small class="tabular">${last ? fmtLocalTime(last) : "—"}</small></div>`;

    const statusHTML = tk.manual_only
      ? `<span class="status st-manual">${t("policy_manual")}</span>`
      : tk.enabled
        ? `<span class="status st-ok">${t("policy_active")}</span>`
        : `<span class="status st-warn">${t("policy_paused")}</span>`;

    const diffDisabled = tk.can_run_diff === false;
    const diffTitle = diffDisabled
      ? (state.lang === "ar" ? "غير متاح مع تفعيل WITH COPY_ONLY" : "Unavailable while WITH COPY_ONLY is enabled")
      : "";
    const logDisabled = tk.can_run_log === false;
    const logTitle = logDisabled
      ? (state.lang === "ar" ? "غير متاح: القواعد المستهدفة بنظام SIMPLE (يتطلب FULL)" : "Unavailable: target DB(s) use SIMPLE recovery model")
      : "";

    return `
    <tr>
      <td>
        <div class="cell-title">${esc(tk.name)}</div>
        <div class="cell-sub">${esc(tk.server_name)}</div>
      </td>
      <td>${statusHTML}</td>
      <td>
        <div class="chip-row">${dbChips}</div>
        <div class="chip-row">${opts}<span class="badge badge-neutral">${esc(ret)}</span></div>
      </td>
      <td class="sched-cell">
        ${slot("Full", fullVal, tk.last_full_run_at, fullMode !== "manual" && tk.enabled)}
        ${slot("Diff", diffVal, tk.last_diff_run_at, tk.diff_enabled && tk.enabled)}
        ${slot("Log", logVal, tk.last_log_run_at, tk.log_enabled && tk.enabled)}
      </td>
      <td>
        <div class="row-actions">
          <button type="button" class="btn btn-primary btn-sm" data-act="run" data-btype="FULL" data-id="${tk.id}">${t("run_full")}</button>
          <button type="button" class="btn btn-secondary btn-sm" data-act="run" data-btype="DIFF" data-id="${tk.id}" ${diffDisabled ? "disabled" : ""} title="${esc(diffTitle)}">${t("run_diff")}</button>
          <button type="button" class="btn btn-secondary btn-sm" data-act="run" data-btype="LOG" data-id="${tk.id}" ${logDisabled ? "disabled" : ""} title="${esc(logTitle)}">${t("run_log")}</button>
        </div>
        <div class="row-actions">
          <button type="button" class="btn btn-secondary btn-sm" data-act="edit-task" data-id="${tk.id}">${t("edit")}</button>
          <button type="button" class="btn btn-secondary btn-sm" data-act="clone-task" data-id="${tk.id}" title="${esc(t("clone_task_tip"))}">${t("clone_task")}</button>
          <button type="button" class="btn btn-danger btn-sm" data-act="del-task" data-id="${tk.id}">${t("del")}</button>
        </div>
      </td>
    </tr>`;
  }).join("");
  grid.innerHTML = `<table class="data-table">
    <thead><tr>
      <th>${t("col_task_name")}</th>
      <th>${t("col_status")}</th>
      <th>${t("col_db_opts")}</th>
      <th>${t("col_schedule")}</th>
      <th>${t("col_actions")}</th>
    </tr></thead><tbody>${rows}</tbody></table>`;
}

async function openTaskDialog(existing = null, opts = {}) {
  if (!state.servers.length) {
    const sd = await api("/api/servers");
    state.servers = sd.servers || [];
  }
  if (!state.servers.length) {
    showToast(state.lang === "ar" ? "أضف سيرفر أولاً قبل إنشاء مهمة." : "Add a server first before creating a task.", true);
    return;
  }
  const isClone = !!(existing && opts.clone);
  const isEdit = !!(existing && !isClone);

  $("#form-task").reset();
  $("#tsk-id").value = isEdit ? existing.id : "";
  $("#tsk-source-id").value = isClone ? existing.id : "";
  state.taskSourceHasEncKey = !!(existing && existing.has_encryption_key);
  state.taskSourceName = existing ? (existing.name || "") : "";

  $("#dlg-task-title").textContent = isClone ? t("dlg_task_clone_title") : isEdit ? t("dlg_task_edit_title") : t("dlg_task_title");
  $("#btn-submit-task").textContent = isClone ? t("btn_save_cloned_task") : t("btn_save_task");
  $("#btn-clone-from-edit").hidden = !isEdit;
  const cloneBanner = $("#tsk-clone-banner");
  if (isClone) {
    cloneBanner.textContent = state.lang === "ar"
      ? `تم نسخ الإعدادات من المهمة "${existing.name}" — عدّل الاسم أو الإعدادات ثم اضغط "${t("btn_save_cloned_task")}".`
      : `Settings copied from "${existing.name}" — adjust the name or options, then click "${t("btn_save_cloned_task")}".`;
    cloneBanner.hidden = false;
  } else {
    cloneBanner.hidden = true;
    cloneBanner.textContent = "";
  }

  $("#tsk-server").innerHTML = state.servers.map((s) => `<option value="${s.id}">${esc(s.name)} (${esc(s.sql_version_name || "SQL")})</option>`).join("");
  $("#tsk-enabled").disabled = false;

  if (existing) {
    $("#tsk-name").value = isClone ? buildUniqueCloneName(existing.name) : (existing.name || "");
    $("#tsk-server").value = existing.server_id;
    const selRadio = document.querySelector(`input[name="db_sel"][value="${existing.database_selection || "selected"}"]`);
    if (selRadio) selRadio.checked = true;
    $("#tsk-enabled").value = existing.enabled ? "1" : "0";
    $("#tsk-full-mode").value = existing.full_schedule?.mode || "daily";
    $("#tsk-full-time").value = existing.full_schedule?.time || "02:00";
    $("#tsk-full-day").value = String(existing.full_schedule?.days?.length ? existing.full_schedule.days[0] : 5);
    $("#tsk-diff-en").checked = !!existing.diff_enabled;
    $("#tsk-diff-hrs").value = Math.max(1, Math.round((existing.diff_schedule?.interval_minutes || 360) / 60));
    $("#tsk-log-en").checked = !!existing.log_enabled;
    $("#tsk-log-mins").value = existing.log_schedule?.interval_minutes || 30;
    $("#tsk-checksum").checked = !!existing.checksum;
    $("#tsk-verify").checked = !!existing.verify_only;
    $("#tsk-copyonly").checked = !!existing.copy_only;
    $("#tsk-compression").value = existing.compression_mode || "auto_smart";
    $("#tsk-ret-mode").value = existing.retention_mode || "chains";
    $("#tsk-ret-chains").value = existing.retention_chains || 7;
    $("#tsk-ret-daily").value = existing.retention_daily || 7;
    $("#tsk-ret-weekly").value = existing.retention_weekly || 4;
    $("#tsk-ret-monthly").value = existing.retention_monthly || 3;
    $("#tsk-notify-fail").checked = !!existing.notify_on_failure;
    $("#tsk-notify-succ").checked = !!existing.notify_on_success;
    $("#tsk-enc-en").checked = !!existing.encryption_enabled;
    $("#tsk-enc-pass-wrap").hidden = !existing.encryption_enabled;
    const gfs = existing.retention_mode === "gfs";
    $("#ret-chains-row").hidden = gfs;
    $("#ret-gfs-row").hidden = !gfs;
  } else {
    $("#tsk-full-day").value = "5";
    $("#tsk-enc-pass-wrap").hidden = true;
    $("#ret-chains-row").hidden = false;
    $("#ret-gfs-row").hidden = true;
  }

  await loadTaskServerDBs(existing ? existing.selected_databases : null);
  $("#dlg-task").showModal();
  if (isClone) {
    $("#tsk-name").focus();
    $("#tsk-name").select();
  }
}

async function loadTaskServerDBs(preselected = null) {
  const srvId = $("#tsk-server").value;
  if (!srvId) return;
  const d = await api(`/api/servers/${srvId}/databases`);
  const dbs = (d.databases || []).filter((x) => !x.is_system);
  state.taskServerDBs = dbs;
  const selSet = preselected ? new Set(preselected) : null;
  $("#tsk-db-checkboxes").innerHTML = dbs.length
    ? dbs.map((db, i) => {
      const checked = selSet ? selSet.has(db.name) : i === 0;
      return `<label class="check-row"><input type="checkbox" class="tsk-db-cb" value="${esc(db.name)}" data-recovery="${esc(db.recovery_model || "FULL")}" ${checked ? "checked" : ""}><span>${esc(db.name)} <small class="muted">(${esc(db.recovery_model)})</small></span></label>`;
    }).join("")
    : `<p class="muted">${t("no_data")}</p>`;
  syncTaskFormState();
}

function getTaskTargetDBs() {
  const selMode = document.querySelector('input[name="db_sel"]:checked')?.value || "selected";
  if (selMode === "all_user") {
    return state.taskServerDBs.filter((d) => String(d.state_desc || "ONLINE").toUpperCase() === "ONLINE");
  }
  const checkedNames = new Set($$(".tsk-db-cb:checked").map((cb) => cb.value));
  return state.taskServerDBs.filter((d) => checkedNames.has(d.name));
}

function resolveTaskCompressionJS(mode, srv) {
  const isExpress = /express/i.test(srv?.sql_edition || "");
  const is2025 = Number(srv?.sql_major_version || 0) >= 17 && !isExpress;
  switch (mode) {
    case "none":
      return { sqlClause: isExpress ? "" : "NO_COMPRESSION", nasGzip: false, label: isExpress ? "Uncompressed" : "NO_COMPRESSION" };
    case "nas_gzip":
      return { sqlClause: isExpress ? "" : "NO_COMPRESSION", nasGzip: true, label: "NAS GZIP" };
    case "sql_zstd":
      if (is2025) return { sqlClause: "COMPRESSION (ALGORITHM = ZSTD)", nasGzip: false, label: "ZSTD" };
      if (!isExpress) return { sqlClause: "COMPRESSION", nasGzip: false, label: "MS_XPRESS" };
      return { sqlClause: "", nasGzip: true, label: "NAS GZIP" };
    case "sql_native":
      if (!isExpress) return { sqlClause: "COMPRESSION", nasGzip: false, label: "MS_XPRESS" };
      return { sqlClause: "", nasGzip: true, label: "NAS GZIP" };
    case "auto_smart":
    default:
      if (is2025) return { sqlClause: "COMPRESSION (ALGORITHM = ZSTD)", nasGzip: false, label: "ZSTD" };
      if (!isExpress) return { sqlClause: "COMPRESSION", nasGzip: false, label: "SQL COMPRESSION" };
      return { sqlClause: "", nasGzip: true, label: "NAS GZIP" };
  }
}

function syncTaskFormState() {
  if (!$("#dlg-task")) return;
  const selMode = document.querySelector('input[name="db_sel"]:checked')?.value || "selected";
  const isAll = selMode === "all_user";
  $("#tsk-db-checkboxes").hidden = isAll;
  const allNote = $("#tsk-all-dbs-note");
  if (isAll) {
    const online = state.taskServerDBs.filter((d) => String(d.state_desc || "ONLINE").toUpperCase() === "ONLINE");
    const simpleCnt = online.filter((d) => String(d.recovery_model || "").toUpperCase() === "SIMPLE").length;
    const fullCnt = online.length - simpleCnt;
    allNote.textContent = state.lang === "ar"
      ? `سيتم نسخ جميع قواعد بيانات المستخدم تلقائياً (${online.length} قاعدة: ${fullCnt} FULL/BULK، ${simpleCnt} SIMPLE).`
      : `All user databases will be backed up automatically (${online.length} DBs: ${fullCnt} FULL/BULK, ${simpleCnt} SIMPLE).`;
    allNote.hidden = false;
  } else {
    allNote.hidden = true;
  }

  const targeted = getTaskTargetDBs();
  const simpleCount = targeted.filter((d) => String(d.recovery_model || "").toUpperCase() === "SIMPLE").length;
  const allSimple = targeted.length > 0 && simpleCount === targeted.length;
  const someSimple = simpleCount > 0 && simpleCount < targeted.length;

  // 1. Full schedule mode visibility
  const fullMode = $("#tsk-full-mode").value;
  $("#field-tsk-full-time").hidden = fullMode === "manual";
  $("#field-tsk-full-day").hidden = fullMode !== "weekly";

  // 2. Simple recovery model vs Transaction Log
  const logCb = $("#tsk-log-en");
  const logNote = $("#tsk-log-simple-note");
  if (allSimple) {
    logCb.checked = false;
    logCb.disabled = true;
    logNote.textContent = state.lang === "ar"
      ? "غير متاح: القاعدة المختارة بنظام SIMPLE — أمر BACKUP LOG يتطلب نظام FULL في SQL Server."
      : "Disabled: selected database uses SIMPLE recovery model — BACKUP LOG requires FULL recovery model.";
    logNote.hidden = false;
  } else {
    logCb.disabled = false;
    if (someSimple && logCb.checked) {
      logNote.textContent = state.lang === "ar"
        ? `سيُنفّذ BACKUP LOG لقواعد FULL ويتم تخطي قواعد SIMPLE تلقائياً (${simpleCount}).`
        : `BACKUP LOG will run for FULL databases and skip SIMPLE databases (${simpleCount}).`;
      logNote.hidden = false;
    } else {
      logNote.hidden = true;
    }
  }

  // 3. Master schedule enable toggle & sub-inputs
  const diffCb = $("#tsk-diff-en");
  const hasAnySched = fullMode !== "manual" || diffCb.checked || logCb.checked;
  const enSel = $("#tsk-enabled");
  if (!hasAnySched) {
    enSel.value = "0";
    enSel.disabled = true;
  } else if (enSel.disabled) {
    enSel.disabled = false;
    enSel.value = "1";
  }
  const schedPaused = hasAnySched && enSel.value === "0";
  $("#tsk-diff-hrs").disabled = !diffCb.checked || schedPaused;
  $("#tsk-log-mins").disabled = !logCb.checked || allSimple || schedPaused;
  $("#tsk-full-time").disabled = fullMode === "manual" || schedPaused;
  $("#tsk-full-day").disabled = fullMode !== "weekly" || schedPaused;

  // 4. Compression compatibility vs selected SQL Server
  const srv = state.servers.find((s) => s.id === $("#tsk-server").value);
  const isExpress = /express/i.test(srv?.sql_edition || "");
  const is2025 = Number(srv?.sql_major_version || 0) >= 17 && !isExpress;
  const compSel = $("#tsk-compression");
  const optZstd = compSel.querySelector('option[value="sql_zstd"]');
  const optNative = compSel.querySelector('option[value="sql_native"]');
  const optAuto = compSel.querySelector('option[value="auto_smart"]');
  if (optZstd) optZstd.disabled = !is2025;
  if (optNative) optNative.disabled = isExpress;
  if ((compSel.value === "sql_zstd" && !is2025) || (compSel.value === "sql_native" && isExpress)) {
    compSel.value = "auto_smart";
  }
  if (optAuto) {
    const targetAlgo = is2025 ? "ZSTD" : !isExpress ? "SQL COMPRESSION" : "NAS GZIP";
    optAuto.textContent = state.lang === "ar"
      ? `تلقائي ذكي → ${targetAlgo}`
      : `Auto Smart → ${targetAlgo}`;
  }

  // 5. WITH COPY_ONLY vs Differential / Log chains
  const copyCb = $("#tsk-copyonly");
  const copyNote = $("#tsk-copyonly-note");
  if (diffCb.checked || logCb.checked) {
    copyCb.checked = false;
    copyCb.disabled = true;
    copyNote.textContent = state.lang === "ar"
      ? "تم تعطيل WITH COPY_ONLY تلقائياً لأن تفعيل Differential أو Transaction Log يتطلب سلسلة LSN كاملة."
      : "WITH COPY_ONLY is disabled while Differential or Transaction Log chains are enabled.";
    copyNote.hidden = false;
  } else {
    copyCb.disabled = false;
    if (copyCb.checked) {
      copyNote.textContent = state.lang === "ar"
        ? "وضع COPY_ONLY يأخذ نسخة Full مستقلة لا تؤثر على سلسلة النسخ الاحتياطي الأساسية في SQL Server."
        : "COPY_ONLY takes a standalone Full backup without affecting the existing SQL Server LSN backup chain.";
      copyNote.hidden = false;
    } else {
      copyNote.hidden = true;
    }
  }

  // 6. Encryption passphrase visibility & retention row visibility
  const encOn = $("#tsk-enc-en").checked;
  $("#tsk-enc-pass-wrap").hidden = !encOn;
  const encHint = $("#tsk-enc-pass-hint");
  if (encHint) {
    if (encOn && state.taskSourceHasEncKey) {
      if ($("#tsk-id").value) {
        encHint.textContent = t("tsk_enc_keep_hint");
        encHint.hidden = false;
      } else if ($("#tsk-source-id").value) {
        encHint.textContent = t("tsk_enc_clone_hint");
        encHint.hidden = false;
      } else {
        encHint.hidden = true;
      }
    } else {
      encHint.hidden = true;
    }
  }
  const isGfs = $("#tsk-ret-mode").value === "gfs";
  $("#ret-chains-row").hidden = isGfs;
  $("#ret-gfs-row").hidden = !isGfs;

  updateTaskCommandPreview(srv, targeted, { allSimple, hasAnySched, schedPaused });
}

function updateTaskCommandPreview(srv, targeted, flags) {
  const pre = $("#tsk-sql-pre");
  if (!pre) return;
  const sampleDB = targeted.length ? targeted[0].name : (state.taskServerDBs[0]?.name || "DatabaseName");
  const fullDBObj = targeted.find((d) => String(d.recovery_model || "").toUpperCase() !== "SIMPLE") || targeted[0];
  const sampleLogDB = fullDBObj ? fullDBObj.name : sampleDB;
  const staging = srv?.default_backup_path || srv?.staging_path || `C:\\SQLBackups`;
  const cleanDir = staging.replace(/[\\/]+$/, "");
  const qBracket = (n) => `[${String(n).replace(/\]/g, "]]")}]`;
  const comp = resolveTaskCompressionJS($("#tsk-compression").value, srv);
  const checksum = $("#tsk-checksum").checked;
  const verify = $("#tsk-verify").checked;
  const copyOnly = $("#tsk-copyonly").checked && !$("#tsk-copyonly").disabled;
  const diffOn = $("#tsk-diff-en").checked;
  const logOn = $("#tsk-log-en").checked && !$("#tsk-log-en").disabled;
  const encOn = $("#tsk-enc-en").checked;
  const fullMode = $("#tsk-full-mode").value;

  const lines = [];
  const schedSummary = !flags.hasAnySched
    ? "Manual only (no automatic schedule)"
    : flags.schedPaused
      ? "Schedule PAUSED (manual run only until enabled)"
      : [
        fullMode === "daily" ? `FULL Daily ${$("#tsk-full-time").value}` : fullMode === "weekly" ? `FULL Weekly (${dayLabel($("#tsk-full-day").value)}) ${$("#tsk-full-time").value}` : "FULL Manual",
        diffOn ? `DIFF every ${$("#tsk-diff-hrs").value || 6}h` : null,
        logOn ? `LOG every ${$("#tsk-log-mins").value || 30}m` : null,
      ].filter(Boolean).join(" | ");

  const xfer = srv?.connection_mode === "esxi_guest" ? "ESXi Guest Ops (443)" : srv?.transfer_method === "unc_push" ? "UNC Share" : "Direct SMB2/3";
  const ret = $("#tsk-ret-mode").value === "gfs"
    ? `GFS ${$("#tsk-ret-daily").value || 7}D/${$("#tsk-ret-weekly").value || 4}W/${$("#tsk-ret-monthly").value || 3}M`
    : `Keep ${$("#tsk-ret-chains").value || 7} full chains`;

  lines.push(`-- Server: ${srv?.name || "—"} (${srv?.sql_version_name || "SQL"} / ${srv?.sql_edition || "—"})`);
  lines.push(`-- Schedule: ${schedSummary}`);
  lines.push(`-- Transfer: ${xfer} | Compression: ${comp.label} | NAS Encryption: ${encOn ? "AES-256-GCM" : "Off"} | Retention: ${ret}`);
  if (targeted.length === 0) {
    lines.push(`-- ⚠ No target database selected yet.`);
  }
  lines.push("");

  const buildWith = (isDiff, isLog) => {
    const parts = [];
    if (isDiff) parts.push("DIFFERENTIAL");
    if (copyOnly && !isDiff) parts.push("COPY_ONLY");
    parts.push("INIT", "FORMAT");
    if (checksum) parts.push("CHECKSUM");
    if (comp.sqlClause) parts.push(comp.sqlClause);
    parts.push(`NAME = N'SynoSQLBackup ${sampleDB.replace(/'/g, "''")} ${isLog ? "LOG" : isDiff ? "DIFF" : "FULL"}'`);
    parts.push("STATS = 10");
    return parts.join(", ");
  };

  lines.push(`-- FULL Backup`);
  lines.push(`BACKUP DATABASE ${qBracket(sampleDB)} TO DISK = N'${cleanDir}\\synosql_FULL.bak' WITH ${buildWith(false, false)};`);
  if (verify) {
    lines.push(`RESTORE VERIFYONLY FROM DISK = N'${cleanDir}\\synosql_FULL.bak' WITH ${checksum ? "CHECKSUM, " : ""}STATS = 10;`);
  }
  if (diffOn) {
    lines.push("");
    lines.push(`-- DIFFERENTIAL Backup`);
    lines.push(`BACKUP DATABASE ${qBracket(sampleDB)} TO DISK = N'${cleanDir}\\synosql_DIFF.bak' WITH ${buildWith(true, false)};`);
    if (verify) {
      lines.push(`RESTORE VERIFYONLY FROM DISK = N'${cleanDir}\\synosql_DIFF.bak' WITH ${checksum ? "CHECKSUM, " : ""}STATS = 10;`);
    }
  }
  if (logOn) {
    lines.push("");
    lines.push(`-- TRANSACTION LOG Backup (FULL/BULK_LOGGED DBs only)`);
    lines.push(`BACKUP LOG ${qBracket(sampleLogDB)} TO DISK = N'${cleanDir}\\synosql_LOG.bak' WITH ${buildWith(false, true)};`);
    if (verify) {
      lines.push(`RESTORE VERIFYONLY FROM DISK = N'${cleanDir}\\synosql_LOG.bak' WITH ${checksum ? "CHECKSUM, " : ""}STATS = 10;`);
    }
  } else if (flags.allSimple) {
    lines.push("");
    lines.push(`-- TRANSACTION LOG skipped (selected DB uses SIMPLE recovery model)`);
  }
  pre.textContent = lines.join("\n");
}

// ---------- Recovery ----------
function renderRecoverySidebar() {
  const list = $("#recovery-db-list");
  const q = state.recSearch.trim().toLowerCase();
  const filtered = state.recoveryDBs.filter((e) => !q || e.database_name.toLowerCase().includes(q) || e.server_name.toLowerCase().includes(q));
  if (!filtered.length) {
    list.innerHTML = `<p class="muted">${t("no_data")}</p>`;
    return;
  }
  list.innerHTML = filtered.map((e) => {
    const active = state.selectedRec && state.selectedRec.server_id === e.server_id && state.selectedRec.database_name === e.database_name;
    return `<button type="button" class="rec-db-item ${active ? "active" : ""}" data-srv="${esc(e.server_id)}" data-db="${esc(e.database_name)}">
      <strong>${esc(e.database_name)}</strong>
      <small>${esc(e.server_name)} · ${esc(e.sql_version_name)}</small>
      <small class="tabular">${e.restore_points} pts · ${fmtBytes(e.total_bytes)}${e.has_encrypted ? " · AES-256" : ""}</small>
    </button>`;
  }).join("");
}

async function loadRecoveryDBs() {
  const [rd, sd] = await Promise.all([api("/api/recovery/databases"), api("/api/servers")]);
  state.recoveryDBs = rd.databases || [];
  state.servers = sd.servers || [];
  if (!state.recoveryDBs.length) {
    renderRecoverySidebar();
    $("#rec-points-tbody").innerHTML = "";
    $("#rec-timeline-strip").innerHTML = "";
    $("#btn-pitr-restore").disabled = true;
    return;
  }
  if (!state.selectedRec && state.recoveryDBs.length) state.selectedRec = state.recoveryDBs[0];
  renderRecoverySidebar();
  if (state.selectedRec) await loadTimeline(state.selectedRec.server_id, state.selectedRec.database_name);
}

async function loadTimeline(serverID, dbName) {
  const d = await api(`/api/recovery/timeline?server_id=${encodeURIComponent(serverID)}&database=${encodeURIComponent(dbName)}`);
  $("#rec-selected-title").textContent = `${dbName}`;
  $("#rec-window-range").textContent = d.min_time ? `${fmtDate(d.min_time)}  →  ${fmtDate(d.max_time)}` : "";
  $("#btn-pitr-restore").disabled = !(d.records && d.records.length);
  if (d.max_time && !$("#rec-pitr-input").value) $("#rec-pitr-input").value = d.max_time.slice(0, 19);

  const recs = d.records || [];
  const asc = [...recs].reverse();
  $("#rec-timeline-strip").innerHTML = asc.map((b, i) => `
    ${i > 0 ? `<span class="tl-arrow" aria-hidden="true">→</span>` : ""}
    <button type="button" class="tl-node ${b.backup_type}" data-act="open-restore" data-rec="${b.id}">
      <strong>${b.backup_type}</strong>
      <span class="tabular">${fmtLocalTime(b.completed_at)}</span>
    </button>`).join("");

  $("#rec-points-tbody").innerHTML = recs.map((b) => {
    const badges = [
      b.compressed ? `<span class="badge">${esc(b.compression_algo)}</span>` : "",
      b.encrypted ? `<span class="badge badge-warn">AES-256</span>` : "",
      b.verified ? `<span class="badge badge-verify">✓ VERIFIED</span>` : "",
      b.pinned ? `<span class="badge badge-brand">PINNED</span>` : "",
    ].join(" ");
    return `
    <tr>
      <td><span class="badge ${b.backup_type === "FULL" ? "badge-brand" : b.backup_type === "DIFF" ? "badge-warn" : "badge-ok"}">${esc(b.backup_type)}</span></td>
      <td class="path-mono tabular">${esc(fmtDate(b.completed_at))}</td>
      <td class="tabular" dir="ltr">${fmtBytes(b.stored_size_bytes)}</td>
      <td><div class="badge-row">${badges || "—"}</div></td>
      <td class="path-mono tabular">${esc(b.last_lsn || "—")}</td>
      <td>
        <div class="btn-group">
          <button type="button" class="btn btn-primary btn-sm" data-act="open-restore" data-rec="${b.id}">${t("restore")}</button>
          <a class="btn btn-secondary btn-sm" href="/api/backups/${b.id}/download?decrypt=true">${t("download")}</a>
          <button type="button" class="btn btn-subtle btn-sm" data-act="pin" data-rec="${b.id}" data-pinned="${!b.pinned}">${b.pinned ? t("unpin") : t("pin")}</button>
        </div>
      </td>
    </tr>`;
  }).join("");
}

function syncRestoreFormState() {
  const mode = document.querySelector('input[name="rst_mode"]:checked')?.value || "new_db";
  const tgtSrv = $("#rst-target-server");
  const tgtDB = $("#rst-target-db");
  const singleCb = $("#rst-single-user");
  const tailCb = $("#rst-tail-log");
  if (mode === "new_db") {
    if (state.selectedRec) tgtSrv.value = state.selectedRec.server_id;
    tgtSrv.disabled = true;
    tgtDB.readOnly = false;
    singleCb.checked = false;
    singleCb.disabled = true;
    tailCb.checked = false;
    tailCb.disabled = true;
  } else if (mode === "overwrite") {
    if (state.selectedRec) {
      tgtSrv.value = state.selectedRec.server_id;
      tgtDB.value = state.selectedRec.database_name;
    }
    tgtSrv.disabled = true;
    tgtDB.readOnly = true;
    singleCb.disabled = false;
    singleCb.checked = true;
    tailCb.disabled = false;
  } else {
    tgtSrv.disabled = false;
    tgtDB.readOnly = false;
    singleCb.checked = false;
    singleCb.disabled = true;
    tailCb.checked = false;
    tailCb.disabled = true;
  }
}

async function openRestoreWizard(targetRecordID, stopAtISO) {
  if (!state.selectedRec) return;
  state.restoreContext = {
    source_server_id: state.selectedRec.server_id,
    source_database: state.selectedRec.database_name,
    target_record_id: targetRecordID || "",
    stop_at: stopAtISO || "",
  };
  $("#rst-target-server").innerHTML = state.servers.map((s) => `<option value="${s.id}" ${s.id === state.selectedRec.server_id ? "selected" : ""}>${esc(s.name)} (${esc(s.sql_version_name || "")})</option>`).join("");
  document.querySelector('input[name="rst_mode"][value="new_db"]').checked = true;
  $("#rst-target-db").value = `${state.selectedRec.database_name}_Restored`;
  $("#rst-pass").value = "";
  syncRestoreFormState();
  await refreshRestorePlan();
  $("#dlg-restore").showModal();
}

async function refreshRestorePlan() {
  if (!state.restoreContext) return;
  const mode = document.querySelector('input[name="rst_mode"]:checked')?.value || "new_db";
  const overwrite = mode === "overwrite";
  const body = {
    ...state.restoreContext,
    target_server_id: $("#rst-target-server").value || state.restoreContext.source_server_id,
    target_database: $("#rst-target-db").value.trim() || state.restoreContext.source_database,
    overwrite,
    single_user: $("#rst-single-user").checked,
    tail_log_backup: $("#rst-tail-log").checked && overwrite,
    passphrase: $("#rst-pass").value,
  };
  try {
    const plan = await api("/api/recovery/plan", { method: "POST", body: JSON.stringify(body) });
    $("#rst-pass-wrap").hidden = !plan.requires_password;
    $("#rst-chain-badges").innerHTML = (plan.chain || []).map((c, i) => `${i > 0 ? "<span>→</span>" : ""}<span class="badge ${c.backup_type === "FULL" ? "badge-brand" : "badge-ok"}">${c.backup_type}: ${esc(c.file_name)}</span>`).join("");

    const alert = $("#rst-compat-alert");
    if (!plan.cross_version_ok) {
      alert.className = "alert-box err";
      alert.textContent = plan.cross_version_msg;
      alert.hidden = false;
      $("#btn-start-restore").disabled = true;
    } else if (plan.cross_version_msg) {
      alert.className = "alert-box ok";
      alert.textContent = plan.cross_version_msg;
      alert.hidden = false;
      $("#btn-start-restore").disabled = false;
    } else {
      alert.hidden = true;
      $("#btn-start-restore").disabled = false;
    }

    $("#rst-file-moves").innerHTML = (plan.file_moves || []).map((mv) => `
      <div class="file-move-row">
        <span class="badge">${esc(mv.logical_name)} (${esc(mv.type)})</span>
        <input type="text" class="mv-input" dir="ltr" data-logical="${esc(mv.logical_name)}" data-type="${esc(mv.type)}" value="${esc(mv.target_path)}">
      </div>`).join("");
    $("#rst-sql-pre").textContent = (plan.sql_preview || []).join("\n");
    $("#rst-summary-meta").textContent = `${plan.source_version || "SQL"} → ${plan.target_version || "SQL"} (${(plan.chain || []).length} steps)`;
  } catch (err) {
    showToast(err.message, true);
  }
}

// ---------- Jobs & Structured Live Log Viewer ----------
async function loadJobs() {
  const d = await api("/api/jobs?limit=100");
  state.jobs = d.jobs || [];
  const runningJob = state.jobs.find((j) => j.status === "running");
  const runningCount = state.jobs.filter((j) => j.status === "running").length;
  updateGlobalIndicators(runningCount, runningJob, null, 0, 0);
  renderFilteredJobs();
}

function renderFilteredJobs() {
  const filtered = state.jobs.filter((j) => {
    if (state.jobFilter === "running") return j.status === "running";
    if (state.jobFilter === "completed") return j.status === "completed";
    if (state.jobFilter === "issues") return j.status === "failed" || j.status === "warning";
    return true;
  });
  renderJobsRows("#jobs-tbody", filtered, true);
}

function renderJobsRows(selector, jobs, showSummary) {
  const tbody = $(selector);
  if (!jobs.length) {
    tbody.innerHTML = `<tr><td colspan="7" class="muted empty-cell">${t("no_data")}</td></tr>`;
    return;
  }
  tbody.innerHTML = jobs.map((j) => {
    const pCls = j.status === "failed" ? "progress-err" : j.status === "completed" ? "progress-ok" : j.status === "warning" ? "progress-warn" : "progress-brand";
    const summaryText = j.speed_bps > 0 && j.status === "running"
      ? `${fmtBytes(j.bytes_transferred)} · ${fmtSpeed(j.speed_bps)}`
      : (j.summary || j.error_message || j.current_step || "");
    return `
    <tr>
      <td><span class="badge badge-neutral">${esc(j.job_type)}</span> <small class="muted" dir="ltr">${esc(j.backup_type || "")}</small></td>
      <td class="col-srv">
        <div class="cell-title">${esc(j.server_name)}</div>
        <div class="cell-sub path-mono">${esc(j.database_name)}</div>
        ${showSummary && summaryText ? `<div class="cell-sub truncate" title="${esc(summaryText)}">${esc(summaryText)}</div>` : ""}
      </td>
      <td>${statusBadge(j.status)}</td>
      <td>
        <div class="inline-prog">
          <progress class="progress-bar ${pCls} progress-sm" max="100" value="${j.progress_pct || 0}"></progress>
          <span class="tabular" dir="ltr">${j.progress_pct || 0}%</span>
        </div>
      </td>
      <td>${verifyBadge(j.verify_status, j.verify_pct)}</td>
      <td class="tabular"><div dir="ltr">${esc(fmtDate(j.started_at))}</div><div class="cell-sub">${fmtDuration(j.started_at, j.completed_at)}</div></td>
      <td>
        <div class="row-actions">
          <button type="button" class="btn btn-secondary btn-sm" data-act="view-job" data-id="${j.id}">${t("log")}</button>
          ${j.status === "running" ? `<button type="button" class="btn btn-danger btn-sm" data-act="cancel-job" data-id="${j.id}">${t("stop")}</button>` : ""}
        </div>
      </td>
    </tr>`;
  }).join("");
}

function renderStructuredLogs(raw) {
  const container = $("#job-logs-list");
  const lines = String(raw || "").split(/\r?\n/).filter((l) => l.trim() !== "");
  if (!lines.length) {
    container.innerHTML = `<div class="log-empty">Waiting for job logs…</div>`;
    return;
  }
  const nearBottom = container.scrollHeight - container.scrollTop - container.clientHeight < 60;
  container.innerHTML = lines.map((line) => {
    const parts = line.split("|");
    if (parts.length >= 3 && /^\d{4}-\d{2}-\d{2}T/.test(parts[0])) {
      const ts = fmtLocalTime(parts[0]);
      const lvl = parts[1].toUpperCase().replace(/[^A-Z]/g, "") || "INFO";
      const msg = parts.slice(2).join("|");
      return `<div class="log-row"><span class="log-ts">${esc(ts)}</span><span class="log-lvl ${esc(lvl)}">${esc(lvl)}</span><span class="log-msg">${esc(msg)}</span></div>`;
    }
    const legacy = line.match(/^\[(\d{2}:\d{2}:\d{2})\]\s*(.*)$/);
    if (legacy) {
      const text = legacy[2];
      let lvl = "INFO";
      if (/^ERROR:/i.test(text)) lvl = "ERROR";
      else if (/^WARN:/i.test(text)) lvl = "WARN";
      else if (/VERIFY/i.test(text)) lvl = "VERIFY";
      else if (/BACKUP|RESTORE|T-SQL/i.test(text)) lvl = "SQL";
      else if (/Downloading|Streaming/i.test(text)) lvl = "STREAM";
      else if (/Completed|SUCCESS/i.test(text)) lvl = "OK";
      return `<div class="log-row"><span class="log-ts">${esc(legacy[1])}</span><span class="log-lvl ${lvl}">${lvl}</span><span class="log-msg">${esc(text)}</span></div>`;
    }
    return `<div class="log-row"><span class="log-ts">—</span><span class="log-lvl INFO">INFO</span><span class="log-msg">${esc(line)}</span></div>`;
  }).join("");
  if (nearBottom) container.scrollTop = container.scrollHeight;
}

function updatePipelineStepper(j) {
  const order = ["connect", "sql_backup", "verify", "transfer"];
  const curPhase = j.phase || (j.status === "completed" ? "done" : "connect");
  const isDone = curPhase === "done" || j.status === "completed" || j.status === "warning";
  const isFailed = j.status === "failed";
  const curIdx = order.indexOf(curPhase);
  const steps = $$("#job-pipeline .pipe-step");

  steps.forEach((el, idx) => {
    el.classList.remove("active", "done", "failed");
    const node = el.querySelector(".pipe-node");
    if (isDone) {
      el.classList.add("done");
      node.textContent = "✓";
    } else if (curPhase === "finalize" && idx <= 3) {
      el.classList.add("done");
      node.textContent = "✓";
    } else if (curPhase === "queued") {
      node.textContent = String(idx + 1);
    } else if (idx < curIdx) {
      el.classList.add("done");
      node.textContent = "✓";
    } else if (idx === curIdx) {
      if (isFailed) {
        el.classList.add("failed");
        node.textContent = "✕";
      } else {
        el.classList.add("active");
        node.textContent = String(idx + 1);
      }
    } else {
      node.textContent = String(idx + 1);
    }
  });
}

async function openJobModal(jobId) {
  state.currentJobId = jobId;
  clearInterval(state.jobTimer);
  clearInterval(state.elapsedTimer);

  const poll = async () => {
    try {
      const d = await api(`/api/jobs/${jobId}`);
      const j = d.job;
      state.currentJobRawLogs = j.logs_text || "";
      state.currentJobStartedAt = j.started_at;

      const sBadge = $("#job-status-badge");
      sBadge.textContent = j.status;
      sBadge.className = `badge ${j.status === "completed" ? "badge-ok" : j.status === "failed" ? "badge-err" : j.status === "warning" ? "badge-warn" : "badge-brand"}`;

      $("#job-step-text").textContent = j.current_step || j.summary || "—";
      $("#job-pct-text").textContent = `${j.progress_pct || 0}%`;

      const pBar = $("#job-progress-bar");
      pBar.value = j.progress_pct || 0;
      pBar.className = `progress-bar progress-lg ${j.status === "failed" ? "progress-err" : j.status === "completed" ? "progress-ok" : j.status === "warning" ? "progress-warn" : "progress-brand"}`;

      $("#job-db-label").textContent = `${j.server_name || ""} · ${j.database_name || ""}`;
      $("#job-bytes-label").textContent = j.bytes_total > 0
        ? `${fmtBytes(j.bytes_transferred)} / ${fmtBytes(j.bytes_total)}`
        : fmtBytes(j.bytes_transferred);
      $("#job-speed-label").textContent = fmtSpeed(j.speed_bps);
      $("#job-elapsed-label").textContent = fmtDuration(j.started_at, j.completed_at);

      // Dedicated Backup Integrity Verification Bar
      const vs = j.verify_status || (j.status === "completed" ? "passed" : "pending");
      const vp = vs === "passed" || vs === "skipped" ? 100 : (j.verify_pct || 0);
      const vBar = $("#job-verify-bar");
      if (vs === "running" && vp <= 5) {
        vBar.removeAttribute("value");
      } else {
        vBar.value = vp;
      }
      vBar.className = `progress-bar progress-md ${vs === "failed" ? "progress-err" : vs === "passed" ? "progress-ok" : vs === "skipped" ? "progress-warn" : "progress-verify"}`;
      $("#job-verify-pct-text").textContent = `${vp}%`;
      const vBadge = $("#job-verify-badge");
      vBadge.className = `badge ${vs === "passed" ? "badge-verify" : vs === "failed" ? "badge-err" : vs === "running" ? "badge-brand" : "badge-neutral"}`;
      vBadge.textContent = vs === "passed" ? "✓ VERIFIED" : vs.toUpperCase();
      $("#job-verify-desc").textContent = t(`verify_${vs}_desc`) !== `verify_${vs}_desc` ? t(`verify_${vs}_desc`) : "";

      updatePipelineStepper(j);
      renderStructuredLogs(j.logs_text || "");

      $("#job-log-dot").classList.toggle("idle", j.status !== "running");
      $("#btn-cancel-job").hidden = j.status !== "running";
      $("#job-error-text").textContent = j.error_message || j.summary || "";

      if (j.status !== "running") {
        clearInterval(state.jobTimer);
        clearInterval(state.elapsedTimer);
        refreshCurrentView();
      }
    } catch {
      clearInterval(state.jobTimer);
      clearInterval(state.elapsedTimer);
    }
  };

  await poll();
  state.jobTimer = setInterval(poll, 1000);
  state.elapsedTimer = setInterval(() => {
    if (state.currentJobStartedAt) {
      $("#job-elapsed-label").textContent = fmtDuration(state.currentJobStartedAt, null);
    }
  }, 1000);
  if (!$("#dlg-job").open) $("#dlg-job").showModal();
}

// ---------- Settings & GitHub Update ----------
function syncSettingsFormState() {
  const toggleGroup = (cbSel, wrapSel) => {
    const on = $(cbSel)?.checked;
    const wrap = $(wrapSel);
    if (!wrap) return;
    wrap.classList.toggle("is-disabled", !on);
    wrap.querySelectorAll("input, select, textarea").forEach((el) => {
      el.disabled = !on;
    });
  };
  toggleGroup("#smtp-enabled", "#smtp-fields");
  toggleGroup("#tg-enabled", "#tg-fields");
  toggleGroup("#wh-enabled", "#wh-fields");
}

async function loadSettings() {
  const s = await api("/api/settings");
  $("#set-backup-root").value = s.backup_root_dir || "";
  $("#set-lang").value = s.language || state.lang;
  $("#set-github-repo").value = s.github_repo || "MohammedXAbdo/synology-sql-backup";
  $("#smtp-enabled").checked = !!s.smtp_config?.enabled;
  $("#smtp-host").value = s.smtp_config?.host || "";
  $("#smtp-port").value = s.smtp_config?.port || 587;
  $("#smtp-user").value = s.smtp_config?.username || "";
  $("#smtp-from").value = s.smtp_config?.from || "";
  $("#smtp-to").value = s.smtp_config?.to || "";
  $("#tg-enabled").checked = !!s.telegram_config?.enabled;
  $("#tg-chat").value = s.telegram_config?.chat_id || "";
  $("#wh-enabled").checked = !!s.webhook_config?.enabled;
  $("#wh-url").value = s.webhook_config?.url || "";
  syncSettingsFormState();
  await loadUpdateStatus();
}

function legacyCopy(text) {
  const previousFocus = document.activeElement;
  const field = Object.assign(document.createElement("textarea"), { value: text });
  field.setAttribute("readonly", "");
  field.style.cssText = "position:fixed;inset-block-start:0;opacity:0";
  document.body.append(field);
  field.select();
  try {
    return document.execCommand("copy");
  } finally {
    field.remove();
    previousFocus?.focus?.({ preventScroll: true });
  }
}

async function copyTextWithFallback(text) {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return legacyCopy(text);
  }
}

const copyTipTimers = new WeakMap();
let lastCopyAnnouncement = "";

function reportCopyResult(button, ok) {
  const tip = button.nextElementSibling;
  if (!tip) return;
  clearTimeout(copyTipTimers.get(button));
  button.removeAttribute("data-copied");
  button.removeAttribute("data-failed");
  let msg = ok ? t("copied_short") : t("copy_failed_short");
  if (msg === lastCopyAnnouncement) msg += "\u00A0";
  lastCopyAnnouncement = msg;
  tip.textContent = "";
  void button.offsetWidth;
  button.setAttribute(ok ? "data-copied" : "data-failed", "");
  requestAnimationFrame(() => { tip.textContent = msg; });
  copyTipTimers.set(button, setTimeout(() => {
    button.removeAttribute("data-copied");
    button.removeAttribute("data-failed");
    tip.textContent = "";
  }, 2000));
}

async function runCopyCommand(button, target) {
  const text = target.matches("input, textarea") ? target.value : target.innerText.trim();
  if (!text) return;
  const ok = await copyTextWithFallback(text);
  reportCopyResult(button, ok);
}

function computePackageSourceURL(repo, arch) {
  const clean = String(repo || "MohammedXAbdo/synology-sql-backup")
    .trim()
    .replace(/^https?:\/\/github\.com\//i, "")
    .replace(/\.git$/i, "")
    .replace(/^\/+|\/+$/g, "");
  const parts = clean.split("/");
  const valid = parts.length === 2 && parts[0] && parts[1] && !clean.includes("..");
  const owner = (valid ? parts[0] : "MohammedXAbdo").toLowerCase();
  const name = valid ? parts[1] : "synology-sql-backup";
  const key = arch === "aarch64" || arch === "arm64" ? "aarch64" : "x86_64";
  return `https://${owner}.github.io/${name}/${key}/index.json`;
}

function syncUpdateIndicators(checkRes) {
  const hasUpdate = !!(checkRes && checkRes.update_available);
  const dot = $("#update-dot");
  if (dot) dot.hidden = !hasUpdate;
  const pill = $("#topbar-update-pill");
  if (pill) {
    if (hasUpdate && checkRes.latest_version) {
      pill.textContent = state.lang === "ar"
        ? `تحديث متاح: v${checkRes.latest_version}`
        : `Update: v${checkRes.latest_version}`;
      pill.hidden = false;
    } else {
      pill.hidden = true;
    }
  }
}

async function loadUpdateStatus({ autoCheck = false } = {}) {
  try {
    const st = await api(`/api/system/update/status${autoCheck ? "?auto=1" : ""}`);
    state.updateArch = st.arch || "";
    state.lastCheck = st.last_check || null;
    state.stagedSPKReady = !!st.staged_spk_ready;
    if ($("#upd-current-badge")) {
      $("#upd-current-badge").textContent = `v${st.current_version || ""} · ${st.arch || ""}`;
    }
    if ($("#set-github-repo") && !$("#set-github-repo").value && st.github_repo) {
      $("#set-github-repo").value = st.github_repo;
    }
    if ($("#pkg-source-url")) {
      const repoVal = $("#set-github-repo")?.value?.trim() || st.github_repo;
      $("#pkg-source-url").value = st.package_source_url && repoVal === st.github_repo
        ? st.package_source_url
        : computePackageSourceURL(repoVal, state.updateArch);
    }
    syncUpdateIndicators(st.last_check);
    if (st.last_check) {
      renderUpdateCheck(st.last_check);
    } else if (autoCheck && !loadUpdateStatus._didInitialCheck) {
      loadUpdateStatus._didInitialCheck = true;
      setTimeout(() => { checkGitHubUpdate({ silent: true }); }, 1500);
    }
    if (st.apply && st.apply.state && st.apply.state !== "idle") {
      renderApplyStatus(st.apply);
      if (["checking", "downloading", "verifying", "restarting"].includes(st.apply.state)) {
        startUpdatePolling(st.current_version);
      }
    }
  } catch {
    // Ignore transient status failures on initial paint
  }
}

function renderUpdateCheck(res) {
  const box = $("#update-result-box");
  if (!box) return;
  box.hidden = false;
  const title = $("#upd-result-title");
  const badge = $("#upd-result-badge");
  const meta = $("#upd-result-meta");
  const notes = $("#upd-result-notes");
  const applyBtn = $("#btn-apply-update");
  const dlLink = $("#link-download-spk");
  const relLink = $("#link-release-page");

  syncUpdateIndicators(res);

  if (res.update_available) {
    box.className = "update-box available";
    title.textContent = state.lang === "ar"
      ? `يتوفر تحديث جديد: v${res.latest_version}`
      : `New update available: v${res.latest_version}`;
    badge.className = "badge badge-brand tabular";
    badge.textContent = res.tag_name || `v${res.latest_version}`;
    applyBtn.hidden = !res.asset_url;
    applyBtn.disabled = false;
  } else {
    box.className = "update-box ok";
    title.textContent = state.lang === "ar"
      ? "أنت تستخدم أحدث إصدار من البرنامج"
      : "You are running the latest version";
    badge.className = "badge badge-ok tabular";
    badge.textContent = `v${res.latest_version || res.current_version}`;
    applyBtn.hidden = true;
  }

  const parts = [
    res.published_at ? fmtDate(res.published_at) : "",
    res.asset_name ? res.asset_name : "",
    res.asset_size > 0 ? fmtBytes(res.asset_size) : "",
    res.has_checksum ? "SHA-256 verified" : "",
  ].filter(Boolean);
  meta.textContent = parts.join(" · ");

  if (res.release_notes) {
    notes.textContent = res.release_notes.replace(/<\/?div[^>]*>\s*/gi, "").trim();
    notes.hidden = false;
  } else {
    notes.hidden = true;
  }

  dlLink.hidden = !res.staged_spk_ready;
  if (res.release_url) {
    relLink.href = res.release_url;
    relLink.hidden = false;
  } else {
    relLink.hidden = true;
  }
}

function renderApplyStatus(apply) {
  const box = $("#update-result-box");
  const wrap = $("#update-progress-wrap");
  const bar = $("#update-progress-bar");
  const txt = $("#update-progress-text");
  const applyBtn = $("#btn-apply-update");
  const dlLink = $("#link-download-spk");
  if (!box || !wrap) return;
  box.hidden = false;
  wrap.hidden = false;
  bar.value = apply.pct || 0;
  if (apply.state === "failed") {
    bar.className = "progress-bar progress-err progress-md";
    box.className = "update-box err";
    txt.textContent = apply.error || apply.message || "Update failed";
    if (applyBtn) applyBtn.disabled = false;
  } else if (apply.state === "restarting" || apply.state === "completed") {
    bar.className = "progress-bar progress-ok progress-md";
    txt.textContent = apply.message || (state.lang === "ar" ? "تم التحقق — جارٍ إعادة تشغيل الخدمة..." : "Verified — restarting service...");
    if (applyBtn) applyBtn.disabled = true;
    if (dlLink && apply.staged_spk_path) dlLink.hidden = false;
  } else {
    bar.className = "progress-bar progress-brand progress-md";
    const bytesPart = apply.bytes_total > 0 ? ` (${fmtBytes(apply.bytes_done)} / ${fmtBytes(apply.bytes_total)})` : "";
    txt.textContent = `${apply.message || apply.state} — ${apply.pct || 0}%${bytesPart}`;
    if (applyBtn) applyBtn.disabled = true;
  }
}

async function checkGitHubUpdate({ silent = false } = {}) {
  const btn = $("#btn-check-update");
  const box = $("#update-result-box");
  if (!silent && (!btn || !box)) return;
  let orig = "";
  if (!silent && btn) {
    btn.disabled = true;
    orig = btn.textContent;
    btn.textContent = state.lang === "ar" ? "جارٍ البحث..." : "Checking...";
  }
  try {
    const repo = $("#set-github-repo")?.value?.trim() || "MohammedXAbdo/synology-sql-backup";
    const res = await api("/api/system/update/check", {
      method: "POST",
      body: JSON.stringify({ github_repo: repo }),
    });
    state.lastCheck = res;
    renderUpdateCheck(res);
    if ($("#update-progress-wrap")) $("#update-progress-wrap").hidden = true;
    if ($("#pkg-source-url")) {
      $("#pkg-source-url").value = computePackageSourceURL(res.repo || repo, state.updateArch);
    }
  } catch (err) {
    if (!silent && box) {
      box.hidden = false;
      box.className = "update-box err";
      $("#upd-result-title").textContent = state.lang === "ar" ? "تعذّر فحص التحديثات" : "Update check failed";
      $("#upd-result-badge").className = "badge badge-err";
      $("#upd-result-badge").textContent = "ERROR";
      $("#upd-result-meta").textContent = err.message;
      $("#upd-result-notes").hidden = true;
      $("#btn-apply-update").hidden = true;
      $("#link-download-spk").hidden = true;
      $("#link-release-page").hidden = true;
    }
  } finally {
    if (!silent && btn) {
      btn.disabled = false;
      btn.textContent = orig;
    }
  }
}

function startUpdatePolling(oldVersion) {
  clearInterval(state.updateTimer);
  let waitingRestart = false;
  state.updateTimer = setInterval(async () => {
    try {
      if (waitingRestart) {
        const h = await fetch("/api/health", { cache: "no-store" });
        if (h.ok) {
          const data = await h.json();
          if (data.version && data.version !== oldVersion) {
            clearInterval(state.updateTimer);
            showToast(state.lang === "ar" ? `تم التحديث إلى v${data.version}` : `Updated to v${data.version}`);
            setTimeout(() => window.location.reload(), 600);
          }
        }
        return;
      }
      const st = await api("/api/system/update/status");
      if (st.apply) {
        renderApplyStatus(st.apply);
        if (st.apply.state === "restarting") {
          waitingRestart = true;
        } else if (st.apply.state === "failed" || st.apply.state === "completed") {
          clearInterval(state.updateTimer);
        }
      }
    } catch {
      if (waitingRestart) {
        // Expected briefly during syscall.Exec restart
        return;
      }
    }
  }, 1000);
}

async function applyGitHubUpdate() {
  const repo = $("#set-github-repo")?.value?.trim() || "MohammedXAbdo/synology-sql-backup";
  const oldVer = ($("#app-version")?.textContent || "").replace(/^v/, "");
  const btn = $("#btn-apply-update");
  if (btn) btn.disabled = true;
  try {
    const res = await api("/api/system/update/apply", {
      method: "POST",
      body: JSON.stringify({ github_repo: repo }),
    });
    if (res.apply) renderApplyStatus(res.apply);
    startUpdatePolling(oldVer);
  } catch (err) {
    if (btn) btn.disabled = false;
    showToast(err.message, true);
  }
}

// ---------- Event Wiring ----------
function wireEvents() {
  $$(".nav-item").forEach((btn) => btn.addEventListener("click", () => setView(btn.dataset.view)));
  $$("[data-goto]").forEach((btn) => btn.addEventListener("click", () => setView(btn.dataset.goto)));

  $("#global-live-pill").addEventListener("click", () => {
    if (state.activeJobId) openJobModal(state.activeJobId);
  });

  $("#btn-lang").addEventListener("click", () => {
    state.lang = state.lang === "ar" ? "en" : "ar";
    localStorage.setItem("syno_lang", state.lang);
    applyLang();
    if (state.lastDiskTotal > 0) {
      $("#sb-disk-free").textContent = state.lang === "ar"
        ? `${fmtBytes(state.lastDiskFree)} متاح`
        : `${fmtBytes(state.lastDiskFree)} free`;
    }
    refreshCurrentView();
  });

  $("#btn-theme").addEventListener("click", () => {
    state.theme = state.theme === "dark" ? "light" : state.theme === "light" ? "auto" : "dark";
    localStorage.setItem("syno_theme", state.theme);
    applyTheme();
  });

  // Declarative dialog close + closedby fallback per Modern Web Guidance
  $$("dialog").forEach((dlg) => {
    dlg.addEventListener("close", () => {
      dlg.returnValue = "";
      if (dlg.id === "dlg-job") {
        clearInterval(state.jobTimer);
        clearInterval(state.elapsedTimer);
      }
    });
    if (!("closedBy" in HTMLDialogElement.prototype) && dlg.getAttribute("closedby") === "any") {
      dlg.addEventListener("click", (event) => {
        if (event.target !== dlg) return;
        const rect = dlg.getBoundingClientRect();
        const inside = rect.top <= event.clientY && event.clientY <= rect.top + rect.height &&
                       rect.left <= event.clientX && event.clientX <= rect.left + rect.width;
        if (!inside) dlg.close();
      });
    }
  });
  if (!("commandForElement" in HTMLButtonElement.prototype)) {
    $$('[command="close"]').forEach((btn) => {
      btn.addEventListener("click", () => {
        const dlg = document.getElementById(btn.getAttribute("commandfor"));
        if (dlg) dlg.close();
      });
    });
  }

  ["#btn-quick-add-server", "#btn-empty-add-srv", "#btn-servers-add"].forEach((s) => $(s)?.addEventListener("click", () => openServerDialog(null)));
  const seedHandler = async () => {
    try {
      await api("/api/demo/seed", { method: "POST" });
      showToast(state.lang === "ar" ? "تم تحميل بيئة الاختبار بنجاح (SQL 2016 / 2022 / 2025)" : "Demo Lab loaded (SQL 2016 / 2022 / 2025)");
      refreshCurrentView();
    } catch (e) { showToast(e.message, true); }
  };
  ["#btn-seed-demo", "#btn-empty-demo"].forEach((s) => $(s)?.addEventListener("click", seedHandler));

  // Server dialog toggles
  $$('input[name="connection_mode"]').forEach((r) => r.addEventListener("change", updateServerModeUI));
  $("#srv-transfer-method").addEventListener("change", updateServerModeUI);
  $("#srv-vm-manual-toggle").addEventListener("change", () => {
    $("#field-srv-vm-manual").hidden = !$("#srv-vm-manual-toggle").checked;
    if ($("#srv-vm-manual-toggle").checked) $("#srv-vm-name").focus();
  });

  $("#btn-discover-vms").addEventListener("click", async () => {
    const box = $("#srv-test-result");
    try {
      const res = await api("/api/esxi/discover-vms", {
        method: "POST",
        body: JSON.stringify({
          server_id: $("#srv-id").value || "",
          esxi_host: $("#srv-esxi-host").value.trim(),
          esxi_user: $("#srv-esxi-user").value.trim(),
          esxi_password: $("#srv-esxi-pass").value,
          esxi_insecure: $("#srv-esxi-insecure").checked,
        }),
      });
      $("#srv-vm-select").innerHTML = (res.vms || []).map((vm) =>
        `<option value="${esc(vm.moref)}" data-name="${esc(vm.name)}">${esc(vm.name)} (${esc(vm.power_state)}, Tools: ${esc(vm.tools_running_status || "?")})</option>`
      ).join("") || `<option value="">No VMs found</option>`;
      box.className = "alert-box ok";
      box.textContent = `Discovered ${(res.vms || []).length} VM(s) from ESXi`;
      box.hidden = false;
    } catch (err) {
      box.className = "alert-box err";
      box.textContent = err.message;
      box.hidden = false;
    }
  });

  $("#srv-vm-select").addEventListener("change", () => {
    if (!$("#srv-vm-manual-toggle").checked) {
      const name = $("#srv-vm-select").selectedOptions[0]?.dataset?.name;
      if (name) $("#srv-vm-name").value = name;
    }
  });

  $("#btn-test-server").addEventListener("click", async () => {
    const box = $("#srv-test-result");
    try {
      const disc = await api("/api/servers/test", { method: "POST", body: JSON.stringify(collectServerPayload()) });
      const parts = [
        `Connected: ${disc.version_info?.name || "SQL Server"} (${disc.version_info?.product_version || ""})`,
        disc.machine_name ? `Host: ${disc.machine_name}` : "",
        `${(disc.databases || []).length} DB(s) found`,
        disc.transfer_check ? `[${disc.transfer_check}]` : "",
      ].filter(Boolean);
      if (disc.smb_warning) {
        box.className = "alert-box warn";
        box.textContent = `${parts.join(" — ")} | ⚠ ${disc.smb_warning}`;
      } else {
        box.className = "alert-box ok";
        box.textContent = parts.join(" — ");
      }
      box.hidden = false;
    } catch (err) {
      box.className = "alert-box err";
      box.textContent = err.message;
      box.hidden = false;
    }
  });

  $("#form-server").addEventListener("submit", async (e) => {
    e.preventDefault();
    const editId = $("#srv-id").value;
    try {
      const res = await api(editId ? `/api/servers/${editId}` : "/api/servers", {
        method: editId ? "PUT" : "POST",
        body: JSON.stringify(collectServerPayload()),
      });
      $("#dlg-server").close();
      showToast(res.sync_warning ? `Saved (Warning: ${res.sync_warning})` : (state.lang === "ar" ? "تم حفظ السيرفر بنجاح" : "Server saved"));
      setView("servers");
    } catch (err) { showToast(err.message, true); }
  });

  // Task dialog live sync & submission
  $("#btn-add-task").addEventListener("click", () => openTaskDialog(null));
  $("#tsk-server").addEventListener("change", () => loadTaskServerDBs(null));
  $("#form-task").addEventListener("change", (e) => {
    if (e.target && e.target.id === "tsk-server") return;
    syncTaskFormState();
  });
  $("#form-task").addEventListener("input", (e) => {
    if (e.target && (e.target.id === "tsk-diff-hrs" || e.target.id === "tsk-log-mins" || e.target.id === "tsk-ret-chains" || e.target.id === "tsk-ret-daily" || e.target.id === "tsk-ret-weekly" || e.target.id === "tsk-ret-monthly" || e.target.id === "tsk-full-time")) {
      syncTaskFormState();
    }
  });

  $("#btn-clone-from-edit").addEventListener("click", () => {
    const srcId = $("#tsk-id").value;
    if (!srcId) return;
    const origName = state.taskSourceName || $("#tsk-name").value.trim();
    $("#tsk-id").value = "";
    $("#tsk-source-id").value = srcId;
    $("#tsk-name").value = buildUniqueCloneName($("#tsk-name").value.trim() || origName);
    $("#dlg-task-title").textContent = t("dlg_task_clone_title");
    $("#btn-submit-task").textContent = t("btn_save_cloned_task");
    $("#btn-clone-from-edit").hidden = true;
    const cloneBanner = $("#tsk-clone-banner");
    cloneBanner.textContent = state.lang === "ar"
      ? `تم نسخ الإعدادات من المهمة "${origName}" — عدّل الاسم أو الإعدادات ثم اضغط "${t("btn_save_cloned_task")}".`
      : `Settings copied from "${origName}" — adjust the name or options, then click "${t("btn_save_cloned_task")}".`;
    cloneBanner.hidden = false;
    syncTaskFormState();
    $("#tsk-name").focus();
    $("#tsk-name").select();
  });

  $("#form-task").addEventListener("submit", async (e) => {
    e.preventDefault();
    const editId = $("#tsk-id").value;
    const sourceTaskId = !editId ? ($("#tsk-source-id").value || "") : "";
    const selMode = document.querySelector('input[name="db_sel"]:checked')?.value || "selected";
    const selectedDBs = $$(".tsk-db-cb:checked").map((cb) => cb.value);
    if (selMode === "selected" && !selectedDBs.length) {
      showToast(state.lang === "ar" ? "يرجى اختيار قاعدة بيانات واحدة على الأقل" : "Select at least one database", true);
      return;
    }
    const encEnabled = $("#tsk-enc-en").checked;
    const encPass = $("#tsk-enc-pass").value;
    if (encEnabled && !encPass && !state.taskSourceHasEncKey) {
      showToast(state.lang === "ar" ? "يرجى إدخال كلمة مرور التشفير" : "Enter an encryption passphrase", true);
      $("#tsk-enc-pass").focus();
      return;
    }
    const fullMode = $("#tsk-full-mode").value;
    const diffEn = $("#tsk-diff-en").checked;
    const logEn = $("#tsk-log-en").checked && !$("#tsk-log-en").disabled;
    const copyOnly = $("#tsk-copyonly").checked && !$("#tsk-copyonly").disabled;
    const hasSched = fullMode !== "manual" || diffEn || logEn;
    const payload = {
      name: $("#tsk-name").value.trim(),
      server_id: $("#tsk-server").value,
      database_selection: selMode,
      selected_databases: selectedDBs,
      enabled: hasSched && $("#tsk-enabled").value === "1",
      full_schedule: {
        mode: fullMode,
        time: $("#tsk-full-time").value,
        days: fullMode === "weekly" ? [Number($("#tsk-full-day").value)] : undefined,
      },
      diff_enabled: diffEn,
      diff_schedule: { mode: "interval_hours", interval_minutes: Number($("#tsk-diff-hrs").value || 6) * 60 },
      log_enabled: logEn,
      log_schedule: { mode: "interval_minutes", interval_minutes: Number($("#tsk-log-mins").value || 30) },
      checksum: $("#tsk-checksum").checked,
      verify_only: $("#tsk-verify").checked,
      copy_only: copyOnly,
      compression_mode: $("#tsk-compression").value,
      encryption_enabled: encEnabled,
      encryption_passphrase: encPass,
      source_task_id: sourceTaskId || undefined,
      retention_mode: $("#tsk-ret-mode").value,
      retention_chains: Number($("#tsk-ret-chains").value || 7),
      retention_daily: Number($("#tsk-ret-daily").value || 7),
      retention_weekly: Number($("#tsk-ret-weekly").value || 4),
      retention_monthly: Number($("#tsk-ret-monthly").value || 3),
      notify_on_failure: $("#tsk-notify-fail").checked,
      notify_on_success: $("#tsk-notify-succ").checked,
    };
    try {
      await api(editId ? `/api/tasks/${editId}` : "/api/tasks", {
        method: editId ? "PUT" : "POST",
        body: JSON.stringify(payload),
      });
      $("#dlg-task").close();
      if (sourceTaskId) {
        showToast(state.lang === "ar" ? "تم إنشاء نسخة جديدة من المهمة بنجاح" : "Cloned backup task created");
      } else {
        showToast(state.lang === "ar" ? "تم حفظ المهمة بنجاح" : "Backup task saved");
      }
      await loadTasks();
    } catch (err) { showToast(err.message, true); }
  });

  // Recovery events
  $("#rec-search-input").addEventListener("input", (e) => {
    state.recSearch = e.target.value;
    renderRecoverySidebar();
  });
  $("#btn-pitr-restore").addEventListener("click", () => {
    const val = $("#rec-pitr-input").value;
    if (!val) return;
    openRestoreWizard("", val.length === 16 ? val + ":00Z" : val + "Z");
  });
  $$('input[name="rst_mode"]').forEach((r) => r.addEventListener("change", () => {
    syncRestoreFormState();
    refreshRestorePlan();
  }));
  $("#rst-target-server").addEventListener("change", refreshRestorePlan);
  $("#btn-refresh-plan").addEventListener("click", refreshRestorePlan);
  $("#rst-single-user").addEventListener("change", refreshRestorePlan);
  $("#rst-tail-log").addEventListener("change", refreshRestorePlan);

  $("#form-restore").addEventListener("submit", async (e) => {
    e.preventDefault();
    const mode = document.querySelector('input[name="rst_mode"]:checked')?.value || "new_db";
    const fileMoves = $$(".mv-input").map((inp) => ({
      logical_name: inp.dataset.logical,
      type: inp.dataset.type,
      target_path: inp.value.trim(),
    }));
    const payload = {
      ...state.restoreContext,
      target_server_id: $("#rst-target-server").value,
      target_database: $("#rst-target-db").value.trim(),
      overwrite: mode === "overwrite",
      single_user: $("#rst-single-user").checked && mode === "overwrite",
      tail_log_backup: $("#rst-tail-log").checked && mode === "overwrite",
      file_moves: fileMoves,
      passphrase: $("#rst-pass").value,
    };
    try {
      const res = await api("/api/recovery/restore", { method: "POST", body: JSON.stringify(payload) });
      $("#dlg-restore").close();
      openJobModal(res.job.id);
    } catch (err) { showToast(err.message, true); }
  });

  // Activity filter pills, clear finished, copy log, cancel job
  $$(".filter-pill").forEach((pill) => {
    pill.addEventListener("click", () => {
      $$(".filter-pill").forEach((p) => p.classList.toggle("active", p === pill));
      state.jobFilter = pill.dataset.jobFilter;
      renderFilteredJobs();
    });
  });
  $("#btn-refresh-jobs").addEventListener("click", loadJobs);
  $("#btn-clear-jobs").addEventListener("click", async () => {
    try {
      const res = await api("/api/jobs/clear", { method: "POST" });
      showToast(state.lang === "ar" ? `تم مسح ${res.deleted || 0} سجل منتهي` : `Cleared ${res.deleted || 0} finished job(s)`);
      await loadJobs();
    } catch (err) { showToast(err.message, true); }
  });
  $("#btn-copy-logs").addEventListener("click", async () => {
    const ok = await copyTextWithFallback(state.currentJobRawLogs || "");
    if (ok) showToast(state.lang === "ar" ? "تم نسخ السجل" : "Log copied to clipboard");
    else showToast(t("copy_failed_short"), true);
  });
  $("#btn-cancel-job").addEventListener("click", async () => {
    if (!state.currentJobId) return;
    try {
      await api(`/api/jobs/${state.currentJobId}/cancel`, { method: "POST" });
      showToast(state.lang === "ar" ? "تم إرسال طلب إيقاف العملية" : "Stop signal sent");
    } catch (err) { showToast(err.message, true); }
  });

  // Declarative copy buttons (Invoker Commands with click fallback per Modern Web Guidance)
  if ("CommandEvent" in window) {
    document.addEventListener("command", (event) => {
      if (event.command === "--copy" && event.source && event.target) {
        runCopyCommand(event.source, event.target);
      }
    }, true);
  } else {
    document.addEventListener("click", (event) => {
      if (event.defaultPrevented) return;
      const button = event.target.closest('button[command="--copy"]');
      if (!button) return;
      const target = document.getElementById(button.getAttribute("commandfor"));
      if (target) runCopyCommand(button, target);
    });
  }

  // Settings & GitHub Update
  ["#smtp-enabled", "#tg-enabled", "#wh-enabled"].forEach((s) => $(s)?.addEventListener("change", syncSettingsFormState));
  const openUpdatePanel = () => {
    setView("settings");
    requestAnimationFrame(() => {
      $("#panel-update")?.scrollIntoView({ behavior: "smooth", block: "nearest" });
    });
  };
  $("#topbar-update-pill")?.addEventListener("click", openUpdatePanel);
  $("#btn-sidebar-update")?.addEventListener("click", async () => {
    openUpdatePanel();
    await checkGitHubUpdate({ silent: false });
  });
  $("#set-github-repo")?.addEventListener("input", (e) => {
    if ($("#pkg-source-url")) {
      $("#pkg-source-url").value = computePackageSourceURL(e.target.value, state.updateArch);
    }
  });
  $("#btn-check-update")?.addEventListener("click", () => checkGitHubUpdate({ silent: false }));
  $("#btn-apply-update")?.addEventListener("click", applyGitHubUpdate);

  $("#settings-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    try {
      const lang = $("#set-lang").value;
      await api("/api/settings", {
        method: "PUT",
        body: JSON.stringify({
          backup_root_dir: $("#set-backup-root").value.trim(),
          language: lang,
          github_repo: $("#set-github-repo").value.trim(),
          smtp_config: {
            enabled: $("#smtp-enabled").checked,
            host: $("#smtp-host").value.trim(),
            port: Number($("#smtp-port").value || 587),
            username: $("#smtp-user").value.trim(),
            password: $("#smtp-pass").value,
            from: $("#smtp-from").value.trim(),
            to: $("#smtp-to").value.trim(),
            use_tls: true,
          },
          telegram_config: {
            enabled: $("#tg-enabled").checked,
            bot_token: $("#tg-token").value,
            chat_id: $("#tg-chat").value.trim(),
          },
          webhook_config: {
            enabled: $("#wh-enabled").checked,
            url: $("#wh-url").value.trim(),
          },
        }),
      });
      state.lang = lang;
      localStorage.setItem("syno_lang", lang);
      applyLang();
      showToast(state.lang === "ar" ? "تم حفظ الإعدادات" : "Settings saved");
    } catch (err) { showToast(err.message, true); }
  });
  $("#btn-test-notify").addEventListener("click", async () => {
    try {
      await api("/api/settings/test-notification", { method: "POST" });
      showToast(state.lang === "ar" ? "تم إرسال الإشعار التجريبي" : "Test alert sent");
    } catch (err) { showToast(err.message, true); }
  });

  // Delegated actions across cards, tables & recovery lists
  document.body.addEventListener("click", async (e) => {
    const recBtn = e.target.closest(".rec-db-item");
    if (recBtn) {
      state.selectedRec = { server_id: recBtn.dataset.srv, database_name: recBtn.dataset.db };
      $$(".rec-db-item").forEach((x) => x.classList.toggle("active", x === recBtn));
      $("#rec-pitr-input").value = "";
      await loadTimeline(recBtn.dataset.srv, recBtn.dataset.db);
      return;
    }

    const btn = e.target.closest("[data-act]");
    if (!btn) return;
    const act = btn.dataset.act;
    const id = btn.dataset.id;
    try {
      if (act === "sync") {
        await api(`/api/servers/${id}/sync`, { method: "POST" });
        showToast(state.lang === "ar" ? "تم تحديث بيانات SQL Server" : "Server synced");
        loadServers();
      } else if (act === "edit-srv") {
        const srv = state.servers.find((x) => x.id === id);
        if (srv) openServerDialog(srv);
      } else if (act === "del-srv") {
        await api(`/api/servers/${id}`, { method: "DELETE" });
        loadServers();
      } else if (act === "edit-task") {
        const tk = state.tasks.find((x) => x.id === id);
        if (tk) openTaskDialog(tk);
      } else if (act === "clone-task") {
        const tk = state.tasks.find((x) => x.id === id);
        if (tk) openTaskDialog(tk, { clone: true });
      } else if (act === "run") {
        const res = await api(`/api/tasks/${id}/run`, { method: "POST", body: JSON.stringify({ backup_type: btn.dataset.btype }) });
        if (res.already_running) {
          showToast(state.lang === "ar" ? "المهمة قيد التنفيذ حالياً — تم فتح السجل المباشر" : "Task already running — opened live monitor");
        }
        openJobModal(res.job.id);
      } else if (act === "del-task") {
        await api(`/api/tasks/${id}`, { method: "DELETE" });
        loadTasks();
      } else if (act === "view-job") {
        openJobModal(id);
      } else if (act === "cancel-job") {
        await api(`/api/jobs/${id}/cancel`, { method: "POST" });
        showToast(state.lang === "ar" ? "تم إرسال طلب إيقاف العملية" : "Stop signal sent");
        refreshCurrentView();
      } else if (act === "open-restore") {
        openRestoreWizard(btn.dataset.rec, "");
      } else if (act === "pin") {
        await api(`/api/backups/${btn.dataset.rec}/pin`, { method: "POST", body: JSON.stringify({ pinned: btn.dataset.pinned === "true" }) });
        if (state.selectedRec) loadTimeline(state.selectedRec.server_id, state.selectedRec.database_name);
      }
    } catch (err) {
      showToast(err.message, true);
    }
  });
}

applyTheme();
applyLang();
wireEvents();
loadOverview();
loadUpdateStatus({ autoCheck: true });
setInterval(() => {
  if (document.visibilityState === "visible" && (state.view === "overview" || state.view === "activity")) {
    refreshCurrentView();
  }
}, 5000);
setInterval(() => {
  if (document.visibilityState === "visible") {
    loadUpdateStatus({ autoCheck: true });
  }
}, 30 * 60 * 1000);
