# Active SQL Backup (`synosqlbackup`) — حزمة Synology DSM 7 الأصلية

[![Latest Release](https://img.shields.io/github/v/release/MohammedXAbdo/synology-sql-backup?label=Download%20.spk)](https://github.com/MohammedXAbdo/synology-sql-backup/releases/latest)

**التنزيل المباشر | Direct Download:** [تحميل أحدث إصدار `.spk` من GitHub Releases](https://github.com/MohammedXAbdo/synology-sql-backup/releases/latest)

تطبيق أصلي لأجهزة **Synology NAS (DSM 7.0+)** بصيغة **`.spk`** مخصص للنسخ الاحتياطي والاسترجاع لقواعد بيانات **Microsoft SQL Server (2016، 2017، 2019، 2022، 2025)** داخل آلات **Windows Server VM** على **VMware ESXi** أو الشبكة الداخلية — بدون Agent داخل الويندوز.

---

## المزايا الرئيسية | Key Features

- **حزمة `.spk` أصلية 100%** لمعماريتي `x86_64` (أجهزة Plus / xs / RS / VirtualDSM) و `aarch64` (ARM64) مبنية بلغة Go كملف تنفيذي ثابت (`CGO_ENABLED=0`) مع واجهة مدمجة ولا تطلب صلاحيات `root`.
- **طريقتا اتصال مرنتان بدون Agent (تُحددان عند إضافة كل سيرفر)**:
  1. **Direct Network (`direct_network`)**: اتصال مباشر عبر TDS (`1433`) مع دعم SQL Auth و Windows/NTLM Auth، وسحب الملفات عبر SMB2/3 (`445`) أو الكتابة مباشرة إلى مجلد Synology UNC Share.
  2. **ESXi / vCenter API (`esxi_guest`)**: اتصال عبر HTTPS (`443`) فقط لاكتشاف الـ VMs وتشغيل النسخ الاحتياطي والاسترجاع داخل Windows Server عبر **VMware Tools Guest Operations** باستخدام `.NET System.Data.SqlClient` (دون فتح بورتات SQL أو SMB!).
- **دعم جميع إصدارات SQL Server من 2016 حتى 2025**:
  - `SQL Server 2016 (13.x)` · `2017 (14.x)` · `2019 (15.x)` · `2022 (16.x)` · `2025 (17.x)`
  - دعم ضغط **ZSTD** الأصلي في SQL Server 2025 مع fallback ذكي إلى Native Compression (`2016–2022`) وضغط **Gzip** من جهة Synology لإصدارات **Express Edition**.
- **Full + Differential + Transaction Log (PITR)** مع تتبع سلاسل LSN وترقية تلقائية إلى Full عند عدم وجود نسخة أساسية.
- **خيارات قابلة للتخصيص لكل مهمة**:
  - `WITH CHECKSUM` · `RESTORE VERIFYONLY` · `WITH COPY_ONLY`
  - التشفير المتدفق **AES-256-GCM** (Chunked `SYNOSQL1` لتوفير الذاكرة)
  - سياسة الاحتفاظ: عدد السلاسل الكاملة أو **GFS** (يومي / أسبوعي / شهري)
  - إشعارات **SMTP Email / Telegram Bot / Webhook**
- **بوابة استرجاع متكاملة**:
  - الاسترجاع لنقطة زمنية محددة (`STOPAT` بالثانية)
  - استبدال القاعدة الأصلية (مع Tail-Log اختياري و `SINGLE_USER`)
  - الاسترجاع كقاعدة بيانات جديدة مع إعادة توجيه مسارات `.mdf`/`.ldf` تلقائياً (`WITH MOVE`)
  - الاسترجاع عبر سيرفر آخر مع فحص توافق الإصدارات (يسمح بـ `2016 → 2025` ويمنع `2025 → 2019`)
  - معاينة أوامر T-SQL قبل التنفيذ + تنزيل مباشر للملفات من المتصفح

---

## التثبيت والتحديث التلقائي على Synology NAS (DSM 7)

### الطريقة 1 (مستوصى بها): عبر Synology Package Center (تحديثات تلقائية)
1. افتح **Package Center** ← **Settings** ← **General** ← اختر **Any publisher**.
2. افتح تبويب **Package Sources** ← اضغط **Add**.
3. اكتب الاسم `Active SQL Backup` والصق الرابط المناسب لمعالج جهازك:
   - **Intel / AMD (`x86_64`):** `https://mohammedxabdo.github.io/synology-sql-backup/x86_64/index.json`
   - **ARM64 (`aarch64`):** `https://mohammedxabdo.github.io/synology-sql-backup/aarch64/index.json`
4. ثبّت **Active SQL Backup** من تبويب **Community**، وستظهر التحديثات وزر **Update** تلقائياً داخل Package Center.

*(كما يمكنك فتح [صفحة مستودع الحزم](https://mohammedxabdo.github.io/synology-sql-backup/) لنسخ الرابط بضغطة زر.)*

### الطريقة 2: التثبيت اليدوي (.spk)
1. اختر ملف الحزمة المناسب لمعالج جهازك من [GitHub Releases](https://github.com/MohammedXAbdo/synology-sql-backup/releases/latest):
   - أجهزة Intel / AMD: `SynoSQLBackup_x86_64_1.5.0-0001.spk`
   - أجهزة ARM64: `SynoSQLBackup_aarch64_1.5.0-0001.spk`
2. افتح **Package Center** في DSM -> **Settings** -> **General** -> اختر **Any publisher** (لأن الحزمة غير موقّعة من متجر Synology).
3. اضغط **Manual Install** وارفع ملف `.spk`.
4. حدد المنفذ (الافتراضي `9850`) واسم المجلد المشترك (الافتراضي `SQLBackups`).
5. بعد التثبيت سيظهر التطبيق في القائمة الرئيسية لـ DSM ويعمل على `http://<NAS_IP>:9850` (مع فحص تحديثات تلقائي داخل التطبيق أيضاً).

## البناء والاختبار من المصدر

```bash
make test    # تشغيل اختبارات Go (crypto, sqlengine, db)
make spk     # بناء حزمتي x86_64 و aarch64 بصيغة .spk داخل dist/
make verify  # فحص هيكل الحزم وصلاحيات DSM 7 وتشغيل اختبار Sandbox كامل
```
