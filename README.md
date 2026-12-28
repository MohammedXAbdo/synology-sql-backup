# Active SQL Backup (`synosqlbackup`) — Native Synology DSM 7 Package

[![Latest Release](https://img.shields.io/github/v/release/MohammedXAbdo/synology-sql-backup?label=Download%20.spk)](https://github.com/MohammedXAbdo/synology-sql-backup/releases/latest)
[![Package Source](https://img.shields.io/badge/Synology%20Package%20Source-GitHub%20Pages-0066cc)](https://mohammedxabdo.github.io/synology-sql-backup/)

**Quick Links:** [Latest Release (`.spk`)](https://github.com/MohammedXAbdo/synology-sql-backup/releases/latest) · [Official DSM 7 Package Source](https://mohammedxabdo.github.io/synology-sql-backup/) · [النسخة العربية (Arabic RTL)](#النسخة-العربية)

Native **Synology NAS (DSM 7.0+)** `.spk` application for **agentless backup and Point-in-Time Recovery (PITR)** of **Microsoft SQL Server (2016, 2017, 2019, 2022, 2025)** running inside **Windows Server VMs** on **VMware ESXi** or directly over the LAN — with zero agents installed inside Windows.

---

## Key Features

- **100% Native DSM 7 `.spk` Package:** Built as a static Go binary (`CGO_ENABLED=0`) for both `x86_64` (`Plus`, `xs`, `RS`, `VirtualDSM`) and `aarch64` (`ARMv8`: `rtd1296`, `rtd1619`, `rtd1619b`, `armada37xx`) with an embedded web console and least-privilege non-root execution.
- **Dual Agentless Transport Modes (per server):**
  1. **Direct Network (`direct_network`):** Connects directly via TDS (`1433`) using SQL or Windows/NTLM authentication, pulling backups via SMB2/3 (`445`) or writing straight to a Synology UNC share.
  2. **ESXi / vCenter API (`esxi_guest`):** Connects over HTTPS (`443`) only to discover VMs and orchestrate SQL backup/restore inside Windows via **VMware Tools Guest Operations** and `.NET System.Data.SqlClient` (no SQL or SMB ports exposed).
- **Full SQL Server 2016–2025 Coverage:**
  - `SQL Server 2016 (13.x)` · `2017 (14.x)` · `2019 (15.x)` · `2022 (16.x)` · `2025 (17.x)`
  - Native **ZSTD** compression on SQL Server 2025, Native Compression (`2016–2022`), `NO_COMPRESSION`, and automatic Synology **Gzip** fallback for **Express Edition**.
  - Live T-SQL command preview aligned 1:1 with task settings (`SIMPLE` recovery guards, `COPY_ONLY` vs Differential/Log rules, and manual-only states).
- **Full + Differential + Transaction Log (PITR) & Task Cloning:** LSN chain tracking, automatic base FULL promotion, and one-click **Clone Task** (from the tasks table or inside Edit Task, safely preserving saved AES-256 passphrases).
- **Security, Verification, Retention & Alerts:**
  - `WITH CHECKSUM` · `RESTORE VERIFYONLY` with live verification progress bar · `WITH COPY_ONLY`
  - Streaming chunked **AES-256-GCM** encryption (`SYNOSQL1`)
  - Retention policies: Keep N Full Chains or **GFS** (Daily / Weekly / Monthly)
  - Notifications via **SMTP Email / Telegram Bot / Webhook**
- **Integrated Recovery Portal:**
  - Second-accurate Point-in-Time Recovery (`STOPAT`)
  - Overwrite original database (optional Tail-Log & `SINGLE_USER`)
  - Restore to a new database with automatic `.mdf`/`.ldf` relocation (`WITH MOVE`)
  - Cross-server restore with version compatibility guard (allows `2016 → 2025`, blocks downgrades like `2025 → 2019`)
  - T-SQL execution plan preview + direct browser download
- **Automatic Updates (DSM Package Center + In-App):**
  - Official **GitHub Pages Package Source** automatically updated on every release so DSM Package Center displays native `Update` notifications.
  - Background auto-check inside the app (at startup, every 6 hours, and on open) with SHA-256-verified one-click updates.
- **Native Synology DSM 7 Web UI:** Bilingual English (LTR) & Arabic (RTL) interface with light/dark mode and bundled offline Google Fonts (**Cairo** & **JetBrains Mono**).

---

## Installation & Automatic Updates on Synology DSM 7

### Method 1 (Recommended): Synology Package Center (Automatic Updates)
1. Open **Package Center** → **Settings** → **General** → set Trust Level to **Any publisher**.
2. Open the **Package Sources** tab → click **Add**.
3. Set Name to `Active SQL Backup` and paste the URL matching your NAS architecture:
   - **Intel / AMD (`x86_64`):** `https://mohammedxabdo.github.io/synology-sql-backup/x86_64/index.json`
   - **ARM64 (`aarch64`):** `https://mohammedxabdo.github.io/synology-sql-backup/aarch64/index.json`
4. Open the **Community** tab and install **Active SQL Backup**. Future updates and the DSM **Update** button will appear natively in Package Center.

*(You can also visit the [Package Source page](https://mohammedxabdo.github.io/synology-sql-backup/) to copy the URL with one click.)*

### Method 2: Manual Installation (`.spk`)
1. Download the `.spk` matching your Synology CPU from [GitHub Releases](https://github.com/MohammedXAbdo/synology-sql-backup/releases/latest):
   - Intel / AMD (`x86_64`): `SynoSQLBackup_x86_64_1.5.0-0001.spk`
   - ARM64 (`aarch64`): `SynoSQLBackup_aarch64_1.5.0-0001.spk`
2. Open **Package Center** → **Settings** → **General** → select **Any publisher**.
3. Click **Manual Install** and upload the `.spk` file.
4. Configure the web port (default: `9850`) and backup shared folder (default: `SQLBackups`).
5. Launch **Active SQL Backup** from DSM's Main Menu (`http://<NAS_IP>:9850`).

---

## Build & Verify from Source

```bash
make test    # Run Go unit tests (with race detector where applicable)
make spk     # Build x86_64 and aarch64 DSM 7 .spk packages in dist/
make verify  # Validate SPK layout, non-root sandbox, catalog, and end-to-end smoke tests
```

---

<div dir="rtl" align="right">

## النسخة العربية

تطبيق أصلي لأجهزة **Synology NAS (DSM 7.0+)** بصيغة **`.spk`** مخصص للنسخ الاحتياطي والاسترجاع لقواعد بيانات **Microsoft SQL Server (2016، 2017، 2019، 2022، 2025)** داخل آلات **Windows Server VM** على **VMware ESXi** أو الشبكة الداخلية — بدون تثبيت أي Agent داخل الويندوز.

### المزايا الرئيسية

- **حزمة `.spk` أصلية 100%:** مبنية بلغة Go كملف تنفيذي ثابت (`CGO_ENABLED=0`) لمعماريتي `x86_64` (أجهزة `Plus` / `xs` / `RS` / `VirtualDSM`) و `aarch64` (`ARMv8`: `rtd1296` / `rtd1619` / `rtd1619b` / `armada37xx`) مع واجهة مدمجة ولا تطلب صلاحيات `root`.
- **طريقتا اتصال مرنتان بدون Agent (تُحددان عند إضافة كل سيرفر):**
  1. **اتصال مباشر (`direct_network`):** عبر TDS (`1433`) بمصادقة SQL أو Windows/NTLM، وسحب الملفات عبر SMB2/3 (`445`) أو الكتابة مباشرة إلى مجلد Synology UNC Share.
  2. **عبر ESXi / vCenter API (`esxi_guest`):** اتصال عبر HTTPS (`443`) فقط لاكتشاف الـ VMs وتشغيل النسخ والاسترجاع داخل الويندوز عبر **VMware Tools Guest Operations** باستخدام `.NET System.Data.SqlClient` (دون فتح بورتات SQL أو SMB).
- **دعم جميع إصدارات SQL Server من 2016 حتى 2025:**
  - `SQL Server 2016 (13.x)` · `2017 (14.x)` · `2019 (15.x)` · `2022 (16.x)` · `2025 (17.x)`
  - دعم ضغط **ZSTD** الأصلي في SQL Server 2025، الضغط الأصلي لإصدارات `2016–2022`، وضع `NO_COMPRESSION`، و fallback ذكي إلى **Gzip** من جهة Synology لإصدارات **Express Edition**.
  - معاينة حية لأوامر T-SQL متوافقة 1:1 مع إعدادات المهمة.
- **Full + Differential + Transaction Log (PITR) ونسخ المهام (`Clone Task`):** تتبع سلاسل LSN مع ترقية تلقائية إلى Full عند غياب نسخة أساسية، وإمكانية نسخ أي مهمة من الجدول أو من نافذة التعديل مع الاحتفاظ بمفتاح التشفير المشفّر.
- **الأمان والتحقق والاحتفاظ والإشعارات:**
  - `WITH CHECKSUM` · `RESTORE VERIFYONLY` مع شريط تحقق مباشر · `WITH COPY_ONLY`
  - تشفير متدفق **AES-256-GCM** (`SYNOSQL1`)
  - سياسة الاحتفاظ: عدد السلاسل الكاملة أو **GFS** (يومي / أسبوعي / شهري)
  - إشعارات **SMTP Email / Telegram Bot / Webhook**
- **بوابة استرجاع متكاملة:** استرجاع لنقطة زمنية محددة (`STOPAT`)، استبدال القاعدة الأصلية (مع Tail-Log اختياري و `SINGLE_USER`)، قاعدة بيانات جديدة مع إعادة توجيه المسارات (`WITH MOVE`) تلقائياً، أو الاسترجاع على سيرفر آخر مع منع الاسترجاع لإصدار أقدم (`2025 → 2019`)، وتنزيل مباشر للملفات.
- **تحديثات تلقائية (Package Center + داخل التطبيق):** مستودع حزم رسمي على GitHub Pages يتحدث تلقائياً مع كل إصدار جديد، بالإضافة إلى فحص تلقائي في الخلفية وتحديث بضغطة زر داخل التطبيق مع التحقق من `SHA-256`.
- **واجهة Synology DSM 7:** عربية (RTL) وإنجليزية (LTR) مع دعم الوضع الليلي والنهاري وخطوط Google Fonts مدمجة أوفلاين (**Cairo** و **JetBrains Mono**).

### التثبيت والتحديث التلقائي على Synology NAS (DSM 7)

#### الطريقة 1 (مستوصى بها): عبر Synology Package Center (تحديثات تلقائية)
1. افتح **Package Center** ← **Settings** ← **General** ← اختر **Any publisher**.
2. افتح تبويب **Package Sources** ← اضغط **Add**.
3. اكتب الاسم `Active SQL Backup` والصق الرابط المناسب لمعالج جهازك:
   - **Intel / AMD (`x86_64`):** `https://mohammedxabdo.github.io/synology-sql-backup/x86_64/index.json`
   - **ARM64 (`aarch64`):** `https://mohammedxabdo.github.io/synology-sql-backup/aarch64/index.json`
4. ثبّت **Active SQL Backup** من تبويب **Community**، وستظهر التحديثات وزر **Update** تلقائياً داخل Package Center.

*(يمكنك أيضاً زيارة [صفحة مستودع الحزم](https://mohammedxabdo.github.io/synology-sql-backup/) لنسخ الرابط بضغطة زر.)*

#### الطريقة 2: التثبيت اليدوي (`.spk`)
1. نزّل ملف الحزمة المناسب لمعالج جهازك من [GitHub Releases](https://github.com/MohammedXAbdo/synology-sql-backup/releases/latest):
   - أجهزة Intel / AMD: `SynoSQLBackup_x86_64_1.5.0-0001.spk`
   - أجهزة ARM64: `SynoSQLBackup_aarch64_1.5.0-0001.spk`
2. افتح **Package Center** في DSM ← **Settings** ← **General** ← اختر **Any publisher**.
3. اضغط **Manual Install** وارفع ملف `.spk`.
4. حدد المنفذ (الافتراضي `9850`) واسم المجلد المشترك (الافتراضي `SQLBackups`).
5. افتح **Active SQL Backup** من القائمة الرئيسية لـ DSM على `http://<NAS_IP>:9850`.

### البناء والاختبار من المصدر

<div dir="ltr" align="left">

```bash
make test    # تشغيل اختبارات Go
make spk     # بناء حزمتي x86_64 و aarch64 بصيغة .spk داخل dist/
make verify  # فحص هيكل الحزم وصلاحيات DSM 7 والفهرس واختبار Sandbox كامل
```

</div>

</div>
