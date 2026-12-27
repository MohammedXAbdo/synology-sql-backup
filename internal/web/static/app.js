const state = {
  lang: localStorage.getItem("syno_lang") || "ar",
  theme: localStorage.getItem("syno_theme") || "auto",
  view: "overview",
  servers: [],
  tasks: [],
  recoveryDBs: [],
  selectedRec: null,
  restoreContext: null,
  currentJobId: null,
  jobTimer: null,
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

function fmtDate(iso) {
  if (!iso) return "—";
  const d = new Date(iso);
  if (isNaN(d.getTime())) return iso;
  return d.toLocaleString(state.lang === "ar" ? "ar-EG" : "en-US", {
    year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit",
  });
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
}

function applyTheme() {
  if (state.theme === "light" || state.theme === "dark") {
    document.documentElement.setAttribute("data-theme", state.theme);
  } else {
    document.documentElement.removeAttribute("data-theme");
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
  let cls = "badge";
  if (s === "online" || s === "completed") cls += " badge-ok";
  else if (s === "warning") cls += " badge-warn";
  else if (s === "error" || s === "failed") cls += " badge-err";
  else if (s === "running") cls += " badge-brand";
  return `<span class="${cls}">${esc(st || "—")}</span>`;
}

function modeLabel(mode) {
  if (mode === "esxi_guest") return `<span class="badge badge-brand">ESXi / VMware Tools</span>`;
  if (mode === "demo_lab") return `<span class="badge badge-warn">Demo Lab VM</span>`;
  return `<span class="badge">Direct (SQL + SMB)</span>`;
}

// ---------- Overview ----------
async function loadOverview() {
  const d = await api("/api/overview");
  state.servers = d.servers || [];
  $("#app-version").textContent = `v${d.version}`;
  $("#m-servers").textContent = d.servers_count;
  $("#m-tasks-sub").textContent = `${d.tasks_count} ${state.lang === "ar" ? "مهام" : "tasks"}`;
  $("#m-dbs").textContent = d.databases_count;
  $("#m-points-sub").textContent = `${d.restore_points} ${state.lang === "ar" ? "نقطة استرجاع" : "restore points"}`;
  $("#m-stored").textContent = fmtBytes(d.stored_bytes);
  if (d.source_bytes > 0) {
    const pct = Math.max(0, Math.round((1 - d.stored_bytes / d.source_bytes) * 100));
    $("#m-ratio-sub").textContent = `${state.lang === "ar" ? "توفير الضغط" : "Savings"}: ${pct}%`;
  } else {
    $("#m-ratio-sub").textContent = "—";
  }
  $("#m-disk-free").textContent = d.disk_total_bytes ? fmtBytes(d.disk_free_bytes) : "—";
  $("#m-backup-root").textContent = d.backup_root || "—";

  $("#overview-empty-banner").hidden = d.servers_count > 0;
  const badge = $("#active-jobs-badge");
  badge.hidden = d.active_jobs === 0;
  badge.textContent = d.active_jobs;
  $("#ov-running-label").textContent = d.active_jobs > 0 ? `${d.active_jobs} running` : "";

  // 7-day chart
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

  // Version breakdown
  const vb = Object.entries(d.version_breakdown || {});
  $("#version-list").innerHTML = vb.length
    ? vb.map(([ver, cnt]) => `<div class="ver-row"><strong>${esc(ver)}</strong><span class="badge badge-brand">${cnt}</span></div>`).join("")
    : `<p class="muted">${t("no_data")}</p>`;

  // Recent jobs
  renderJobsRows("#ov-jobs-tbody", d.recent_jobs || [], false);
}

// ---------- Servers ----------
async function loadServers() {
  const d = await api("/api/servers");
  state.servers = d.servers || [];
  const tbody = $("#servers-tbody");
  if (!state.servers.length) {
    tbody.innerHTML = `<tr><td colspan="6" class="muted">${t("no_data")}</td></tr>`;
    return;
  }
  tbody.innerHTML = state.servers.map((s) => `
    <tr>
      <td><strong>${esc(s.name)}</strong><div class="muted path-mono">${esc(s.vm_name || s.host || "—")}</div></td>
      <td>${modeLabel(s.connection_mode)}<div class="muted">${esc(s.transfer_method)}</div></td>
      <td><strong>${esc(s.sql_version_name || "—")}</strong><div class="muted">${esc(s.sql_edition || "")} ${esc(s.sql_build || "")}</div></td>
      <td><span class="badge">${s.database_count} DB</span></td>
      <td>${statusBadge(s.status)}${s.last_error ? `<div class="muted" title="${esc(s.last_error)}">${esc(s.last_error.slice(0, 48))}</div>` : ""}</td>
      <td>
        <div class="btn-group">
          <button type="button" class="btn btn-secondary btn-sm" data-act="sync" data-id="${s.id}">${t("sync")}</button>
          <button type="button" class="btn btn-danger btn-sm" data-act="del-srv" data-id="${s.id}">${t("del")}</button>
        </div>
      </td>
    </tr>`).join("");
}

function openServerDialog() {
  $("#form-server").reset();
  $("#srv-id").value = "";
  $("#srv-test-result").hidden = true;
  $("#srv-vm-select").innerHTML = `<option value="">—</option>`;
  $("#srv-vm-manual-toggle").checked = false;
  $("#field-srv-vm-manual").hidden = true;
  $("#srv-vm-name").value = "";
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

// ---------- Tasks ----------
async function loadTasks() {
  const [td, sd] = await Promise.all([api("/api/tasks"), api("/api/servers")]);
  state.tasks = td.tasks || [];
  state.servers = sd.servers || [];
  const tbody = $("#tasks-tbody");
  if (!state.tasks.length) {
    tbody.innerHTML = `<tr><td colspan="6" class="muted">${t("no_data")}</td></tr>`;
    return;
  }
  tbody.innerHTML = state.tasks.map((tk) => {
    const opts = [
      tk.checksum ? "CHECKSUM" : "",
      tk.verify_only ? "VERIFYONLY" : "",
      tk.compression_mode !== "none" ? tk.compression_mode.toUpperCase() : "",
      tk.encryption_enabled ? "AES-256" : "",
      tk.copy_only ? "COPY_ONLY" : "",
    ].filter(Boolean).map((x) => `<span class="badge">${esc(x)}</span>`).join(" ");
    const ret = tk.retention_mode === "gfs"
      ? `GFS ${tk.retention_daily}D/${tk.retention_weekly}W/${tk.retention_monthly}M`
      : `Keep ${tk.retention_chains} chains`;
    const dbs = tk.database_selection === "all_user" ? "ALL USER DBs" : (tk.selected_databases || []).join(", ");
    const sched = `Full: ${tk.full_schedule?.mode || "daily"} ${tk.full_schedule?.time || ""}` +
      (tk.diff_enabled ? ` | Diff: ${Math.round((tk.diff_schedule?.interval_minutes || 360) / 60)}h` : "") +
      (tk.log_enabled ? ` | Log: ${tk.log_schedule?.interval_minutes || 30}m` : "");
    return `
    <tr>
      <td><strong>${esc(tk.name)}</strong><div class="muted">${esc(dbs)}</div></td>
      <td>${esc(tk.server_name)}</td>
      <td class="path-mono">${esc(sched)}</td>
      <td><div class="badge-row">${opts}</div></td>
      <td><span class="badge">${esc(ret)}</span></td>
      <td>
        <div class="btn-group">
          <button type="button" class="btn btn-primary btn-sm" data-act="run" data-btype="FULL" data-id="${tk.id}">${t("run_full")}</button>
          <button type="button" class="btn btn-secondary btn-sm" data-act="run" data-btype="DIFF" data-id="${tk.id}">${t("run_diff")}</button>
          <button type="button" class="btn btn-secondary btn-sm" data-act="run" data-btype="LOG" data-id="${tk.id}">${t("run_log")}</button>
          <button type="button" class="btn btn-danger btn-sm" data-act="del-task" data-id="${tk.id}">${t("del")}</button>
        </div>
      </td>
    </tr>`;
  }).join("");
}

async function openTaskDialog() {
  if (!state.servers.length) {
    const sd = await api("/api/servers");
    state.servers = sd.servers || [];
  }
  if (!state.servers.length) {
    showToast(state.lang === "ar" ? "أضف سيرفر أولاً قبل إنشاء مهمة." : "Add a server first before creating a task.", true);
    return;
  }
  $("#form-task").reset();
  $("#tsk-id").value = "";
  $("#tsk-server").innerHTML = state.servers.map((s) => `<option value="${s.id}">${esc(s.name)} (${esc(s.sql_version_name || "SQL")})</option>`).join("");
  $("#tsk-enc-pass-wrap").hidden = true;
  $("#ret-chains-row").hidden = false;
  $("#ret-gfs-row").hidden = true;
  await loadTaskServerDBs();
  $("#dlg-task").showModal();
}

async function loadTaskServerDBs() {
  const srvId = $("#tsk-server").value;
  if (!srvId) return;
  const d = await api(`/api/servers/${srvId}/databases`);
  const dbs = (d.databases || []).filter((x) => !x.is_system);
  $("#tsk-db-checkboxes").innerHTML = dbs.length
    ? dbs.map((db, i) => `<label class="check-row"><input type="checkbox" class="tsk-db-cb" value="${esc(db.name)}" ${i === 0 ? "checked" : ""}><span>${esc(db.name)} <small class="muted">(${esc(db.recovery_model)})</small></span></label>`).join("")
    : `<p class="muted">${t("no_data")}</p>`;
}

// ---------- Recovery ----------
async function loadRecoveryDBs() {
  const [rd, sd] = await Promise.all([api("/api/recovery/databases"), api("/api/servers")]);
  state.recoveryDBs = rd.databases || [];
  state.servers = sd.servers || [];
  const list = $("#recovery-db-list");
  if (!state.recoveryDBs.length) {
    list.innerHTML = `<p class="muted">${t("no_data")}</p>`;
    $("#rec-points-tbody").innerHTML = "";
    $("#rec-timeline-strip").innerHTML = "";
    $("#btn-pitr-restore").disabled = true;
    return;
  }
  list.innerHTML = state.recoveryDBs.map((e) => {
    const active = state.selectedRec && state.selectedRec.server_id === e.server_id && state.selectedRec.database_name === e.database_name;
    return `<button type="button" class="rec-db-item ${active ? "active" : ""}" data-srv="${esc(e.server_id)}" data-db="${esc(e.database_name)}">
      <strong>${esc(e.database_name)}</strong>
      <small>${esc(e.server_name)} · ${esc(e.sql_version_name)}</small>
      <small>${e.restore_points} pts · ${fmtBytes(e.total_bytes)}${e.has_encrypted ? " · AES-256" : ""}</small>
    </button>`;
  }).join("");

  if (!state.selectedRec && state.recoveryDBs.length) {
    state.selectedRec = state.recoveryDBs[0];
  }
  if (state.selectedRec) {
    await loadTimeline(state.selectedRec.server_id, state.selectedRec.database_name);
  }
}

async function loadTimeline(serverID, dbName) {
  const d = await api(`/api/recovery/timeline?server_id=${encodeURIComponent(serverID)}&database=${encodeURIComponent(dbName)}`);
  $("#rec-selected-title").textContent = `${dbName}`;
  $("#rec-window-range").textContent = d.min_time ? `${fmtDate(d.min_time)}  →  ${fmtDate(d.max_time)}` : "";
  $("#btn-pitr-restore").disabled = !(d.records && d.records.length);
  if (d.max_time && !$("#rec-pitr-input").value) {
    $("#rec-pitr-input").value = d.max_time.slice(0, 19);
  }

  const recs = d.records || [];
  const asc = [...recs].reverse();
  $("#rec-timeline-strip").innerHTML = asc.map((b) => `
    <button type="button" class="tl-node ${b.backup_type}" data-act="open-restore" data-rec="${b.id}">
      <strong>${b.backup_type}</strong>
      <span>${b.completed_at.slice(11, 19)}</span>
    </button>`).join("");

  $("#rec-points-tbody").innerHTML = recs.map((b) => {
    const badges = [
      b.compressed ? `<span class="badge">${esc(b.compression_algo)}</span>` : "",
      b.encrypted ? `<span class="badge badge-brand">AES-256</span>` : "",
      b.verified ? `<span class="badge badge-ok">VERIFIED</span>` : "",
      b.pinned ? `<span class="badge badge-warn">PINNED</span>` : "",
    ].join(" ");
    return `
    <tr>
      <td><span class="badge ${b.backup_type === "FULL" ? "badge-brand" : b.backup_type === "DIFF" ? "badge-warn" : "badge-ok"}">${esc(b.backup_type)}</span></td>
      <td class="path-mono">${esc(fmtDate(b.completed_at))}</td>
      <td dir="ltr">${fmtBytes(b.stored_size_bytes)}</td>
      <td><div class="badge-row">${badges || "—"}</div></td>
      <td class="path-mono">${esc(b.last_lsn || "—")}</td>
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
  await refreshRestorePlan();
  $("#dlg-restore").showModal();
}

async function refreshRestorePlan() {
  if (!state.restoreContext) return;
  const mode = document.querySelector('input[name="rst_mode"]:checked')?.value || "new_db";
  const overwrite = mode === "overwrite";
  const targetSrv = $("#rst-target-server").value || state.restoreContext.source_server_id;
  const targetDB = $("#rst-target-db").value.trim() || state.restoreContext.source_database;
  const body = {
    ...state.restoreContext,
    target_server_id: targetSrv,
    target_database: targetDB,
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

// ---------- Jobs ----------
async function loadJobs() {
  const d = await api("/api/jobs?limit=80");
  renderJobsRows("#jobs-tbody", d.jobs || [], true);
}

function renderJobsRows(selector, jobs, showSummary) {
  const tbody = $(selector);
  if (!jobs.length) {
    tbody.innerHTML = `<tr><td colspan="${showSummary ? 8 : 7}" class="muted">${t("no_data")}</td></tr>`;
    return;
  }
  tbody.innerHTML = jobs.map((j) => `
    <tr>
      <td><span class="badge">${esc(j.job_type)}</span> <small class="muted" dir="ltr">${esc(j.backup_type || "")}</small></td>
      <td>${esc(j.server_name)}</td>
      <td>${esc(j.database_name)}</td>
      <td>${statusBadge(j.status)}</td>
      <td dir="ltr">${j.progress_pct}%</td>
      ${showSummary ? `<td>${esc(j.summary || j.error_message || j.current_step || "—")}</td>` : ""}
      <td class="path-mono">${esc(fmtDate(j.started_at))}</td>
      <td><button type="button" class="btn btn-secondary btn-sm" data-act="view-job" data-id="${j.id}">${t("log")}</button></td>
    </tr>`).join("");
}

async function openJobModal(jobId) {
  state.currentJobId = jobId;
  clearInterval(state.jobTimer);
  const poll = async () => {
    try {
      const d = await api(`/api/jobs/${jobId}`);
      const j = d.job;
      $("#job-status-badge").textContent = j.status;
      $("#job-status-badge").className = `badge ${j.status === "completed" ? "badge-ok" : j.status === "failed" ? "badge-err" : j.status === "warning" ? "badge-warn" : "badge-brand"}`;
      $("#job-step-text").textContent = j.current_step || j.summary || "";
      $("#job-pct-text").textContent = `${j.progress_pct}%`;
      $("#job-progress-bar").value = j.progress_pct;
      $("#job-progress-bar").textContent = `${j.progress_pct}%`;
      $("#job-logs-pre").textContent = j.logs_text || "…";
      $("#job-logs-pre").scrollTop = $("#job-logs-pre").scrollHeight;
      $("#job-error-text").textContent = j.error_message || j.summary || "";
      if (j.status !== "running") {
        clearInterval(state.jobTimer);
        refreshCurrentView();
      }
    } catch { clearInterval(state.jobTimer); }
  };
  await poll();
  state.jobTimer = setInterval(poll, 1000);
  if (!$("#dlg-job").open) $("#dlg-job").showModal();
}

// ---------- Settings ----------
async function loadSettings() {
  const s = await api("/api/settings");
  $("#set-backup-root").value = s.backup_root_dir || "";
  $("#set-lang").value = s.language || state.lang;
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
}

// ---------- Event Wiring ----------
function wireEvents() {
  $$(".nav-item").forEach((btn) => btn.addEventListener("click", () => setView(btn.dataset.view)));
  $$("[data-goto]").forEach((btn) => btn.addEventListener("click", () => setView(btn.dataset.goto)));

  $("#btn-lang").addEventListener("click", () => {
    state.lang = state.lang === "ar" ? "en" : "ar";
    localStorage.setItem("syno_lang", state.lang);
    applyLang();
    refreshCurrentView();
  });

  $("#btn-theme").addEventListener("click", () => {
    state.theme = state.theme === "dark" ? "light" : state.theme === "light" ? "auto" : "dark";
    localStorage.setItem("syno_theme", state.theme);
    applyTheme();
  });

  // Fallback for declarative command="close" on older browsers
  $$("dialog").forEach((dlg) => {
    dlg.addEventListener("close", () => {
      dlg.returnValue = "";
      if (dlg.id === "dlg-job") clearInterval(state.jobTimer);
    });
  });
  if (!("commandForElement" in HTMLButtonElement.prototype)) {
    $$('[command="close"]').forEach((btn) => {
      btn.addEventListener("click", () => {
        const dlg = document.getElementById(btn.getAttribute("commandfor"));
        if (dlg) dlg.close();
      });
    });
  }

  ["#btn-quick-add-server", "#btn-empty-add-srv", "#btn-servers-add"].forEach((s) => $(s)?.addEventListener("click", openServerDialog));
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
    try {
      const res = await api("/api/servers", { method: "POST", body: JSON.stringify(collectServerPayload()) });
      $("#dlg-server").close();
      showToast(res.sync_warning ? `Saved (Warning: ${res.sync_warning})` : (state.lang === "ar" ? "تم حفظ السيرفر بنجاح" : "Server saved"));
      setView("servers");
    } catch (err) { showToast(err.message, true); }
  });

  // Task dialog
  $("#btn-add-task").addEventListener("click", openTaskDialog);
  $("#tsk-server").addEventListener("change", loadTaskServerDBs);
  $("#tsk-enc-en").addEventListener("change", () => { $("#tsk-enc-pass-wrap").hidden = !$("#tsk-enc-en").checked; });
  $("#tsk-ret-mode").addEventListener("change", () => {
    const gfs = $("#tsk-ret-mode").value === "gfs";
    $("#ret-chains-row").hidden = gfs;
    $("#ret-gfs-row").hidden = !gfs;
  });

  $("#form-task").addEventListener("submit", async (e) => {
    e.preventDefault();
    const selMode = document.querySelector('input[name="db_sel"]:checked')?.value || "selected";
    const selectedDBs = $$(".tsk-db-cb:checked").map((cb) => cb.value);
    const payload = {
      name: $("#tsk-name").value.trim(),
      server_id: $("#tsk-server").value,
      database_selection: selMode,
      selected_databases: selectedDBs,
      enabled: $("#tsk-enabled").value === "1",
      full_schedule: { mode: $("#tsk-full-mode").value, time: $("#tsk-full-time").value },
      diff_enabled: $("#tsk-diff-en").checked,
      diff_schedule: { mode: "interval_hours", interval_minutes: Number($("#tsk-diff-hrs").value || 6) * 60 },
      log_enabled: $("#tsk-log-en").checked,
      log_schedule: { mode: "interval_minutes", interval_minutes: Number($("#tsk-log-mins").value || 30) },
      checksum: $("#tsk-checksum").checked,
      verify_only: $("#tsk-verify").checked,
      copy_only: $("#tsk-copyonly").checked,
      compression_mode: $("#tsk-compression").value,
      encryption_enabled: $("#tsk-enc-en").checked,
      encryption_passphrase: $("#tsk-enc-pass").value,
      retention_mode: $("#tsk-ret-mode").value,
      retention_chains: Number($("#tsk-ret-chains").value || 7),
      retention_daily: Number($("#tsk-ret-daily").value || 7),
      retention_weekly: Number($("#tsk-ret-weekly").value || 4),
      retention_monthly: Number($("#tsk-ret-monthly").value || 3),
      notify_on_failure: $("#tsk-notify-fail").checked,
      notify_on_success: $("#tsk-notify-succ").checked,
    };
    try {
      await api("/api/tasks", { method: "POST", body: JSON.stringify(payload) });
      $("#dlg-task").close();
      showToast(state.lang === "ar" ? "تم إنشاء المهمة بنجاح" : "Backup task created");
      await loadTasks();
    } catch (err) { showToast(err.message, true); }
  });

  // Recovery events
  $("#btn-pitr-restore").addEventListener("click", () => {
    const val = $("#rec-pitr-input").value;
    if (!val) return;
    openRestoreWizard("", val.length === 16 ? val + ":00Z" : val + "Z");
  });
  $$('input[name="rst_mode"]').forEach((r) => r.addEventListener("change", () => {
    const mode = document.querySelector('input[name="rst_mode"]:checked')?.value;
    if (mode === "overwrite" && state.selectedRec) {
      $("#rst-target-server").value = state.selectedRec.server_id;
      $("#rst-target-db").value = state.selectedRec.database_name;
    } else if (mode === "new_db" && state.selectedRec) {
      $("#rst-target-server").value = state.selectedRec.server_id;
      $("#rst-target-db").value = `${state.selectedRec.database_name}_Restored`;
    }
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
      single_user: $("#rst-single-user").checked,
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

  // Refresh & Settings
  $("#btn-refresh-jobs").addEventListener("click", loadJobs);
  $("#settings-form").addEventListener("submit", async (e) => {
    e.preventDefault();
    try {
      const lang = $("#set-lang").value;
      await api("/api/settings", {
        method: "PUT",
        body: JSON.stringify({
          backup_root_dir: $("#set-backup-root").value.trim(),
          language: lang,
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

  // Delegated clicks inside tables & recovery lists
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
      } else if (act === "del-srv") {
        await api(`/api/servers/${id}`, { method: "DELETE" });
        loadServers();
      } else if (act === "run") {
        const res = await api(`/api/tasks/${id}/run`, { method: "POST", body: JSON.stringify({ backup_type: btn.dataset.btype }) });
        openJobModal(res.job.id);
      } else if (act === "del-task") {
        await api(`/api/tasks/${id}`, { method: "DELETE" });
        loadTasks();
      } else if (act === "view-job") {
        openJobModal(id);
      } else if (act === "open-restore") {
        openRestoreWizard(btn.dataset.rec, "");
      } else if (act === "pin") {
        await api(`/api/backups/${btn.dataset.rec}/pin`, { method: "POST", body: JSON.stringify({ pinned: btn.dataset.pinned === "true" }) });
        if (state.selectedRec) loadTimeline(state.selectedRec.server_id, state.selectedRec.database_name);
      }
    } catch (err) { showToast(err.message, true); }
  });
}

applyTheme();
applyLang();
wireEvents();
setView("overview");
