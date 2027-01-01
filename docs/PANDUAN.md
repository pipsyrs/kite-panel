# Panduan pengguna

Cara mengelola website dengan KitePanel. English: [USER-GUIDE.md](USER-GUIDE.md).
Cara memasang, memperbarui, dan memulihkan panel ada di [panduan admin](ADMIN-GUIDE.md) (bahasa Inggris).

**Isi:** [Langkah pertama](#langkah-pertama) · [Website](#website) · [SSL](#ssl-https) · [Database](#database) ·
[File dan FTP](#file-dan-ftp) · [Email](#email) · [Backup](#backup) · [Keamanan](#keamanan) ·
[Monitoring dan peringatan](#monitoring-dan-peringatan) · [Pengguna](#pengguna) · [Jika ada masalah](#jika-ada-masalah)

Tips: **Ctrl+K** mencari semua halaman, website, dan database.

## Langkah pertama

1. **Profil & keamanan**: ganti kata sandi, aktifkan login dua langkah, dan simpan kode pemulihannya.
2. **App Store**: pasang Nginx, PHP, MariaDB, dan Certbot. Ini cukup untuk kebanyakan website.
3. **Keamanan**: nyalakan firewall. Port panel dan SSH tetap terbuka dengan sendirinya.
4. **Backup**: tambahkan jadwal dan atur penyimpanan off-site.

Pemasangan dan pekerjaan lama lainnya berjalan sebagai tugas. Halamannya boleh ditinggalkan; **Aktivitas**
menampilkan progres dan log lengkapnya.

## Website

**Arahkan domain dulu.** Di penyedia domain, buat **A record** untuk `example.com` (dan `www`) ke alamat IP server.
Perubahan ini butuh beberapa menit sampai beberapa jam.

**Website → Tambah website**, lalu pilih jenisnya:

| Jenis | Untuk |
|---|---|
| PHP | Laravel (dipasangkan otomatis beserta database), atau file PHP sendiri. WordPress ditambahkan di menu **WordPress** |
| Statis | file HTML, CSS, dan JavaScript |
| Reverse proxy | program yang sudah berjalan di sebuah port di server ini |
| Node.js, Python, Go | aplikasi sendiri; KitePanel menjalankan dan menjaganya tetap hidup |

File website ada di `/www/wwwroot/example.com`. Setiap website punya user Linux sendiri, jadi satu website tidak bisa
membaca file website lain.

Buka sebuah website untuk mengubahnya:

- **Pengaturan**: domain, versi PHP, document root, menonaktifkan website.
- **Akses & PHP**: redirect, perlindungan kata sandi, mode pemeliharaan, batas unggah dan memori.
- **Git**: deploy dari GitHub, GitLab, atau Git lain, manual atau setiap kali push.
- **Log**: kunjungan, error, dan request yang diblokir.
- **Salin**: salinan di domain lain untuk mencoba perubahan dengan aman.

Saat menghapus website, Anda ditanya apakah file dan databasenya ikut dihapus. Buat backup dulu.

## WordPress

Menu **WordPress** menampilkan semua website WordPress di server, termasuk yang Anda unggah sendiri. Setiap website
hanya ada di satu menu, jadi website ini tidak tampil di **Website**. Domain, SSL, PHP, dan pengaturan lainnya ada di
**Pengaturan website** pada menu aksi website itu.

- **Tambah WordPress** membuat website dan databasenya, lalu memasang WordPress.
- **Masuk** membuka wp-admin dalam keadaan sudah login. Alamatnya berlaku sekali pakai, selama satu menit.
- **Perbarui semua** memperbarui plugin, tema, dan WordPress. Untuk beberapa website, centang lalu pilih **Perbarui**.
- Klik sebuah website untuk melihat plugin, tema, dan administratornya: nyalakan, matikan, pasang, hapus, atau buat
  password baru.
- **WP Sets** adalah kumpulan plugin dan tema yang sering Anda pakai bersama. Buat sekali, lalu pasang di website mana pun.
- **Salin data** menyalin plugin, tema, dan tabel database ke WordPress lain. Yang namanya sama di sana akan ditimpa.
  Menyalin `users` dan `usermeta` juga mengganti siapa yang bisa login.
- **Statistik** menjumlahkan trafik semua website WordPress.

Backup dibuat sebelum setiap pembaruan, penghapusan, dan salin data. Jika tidak bisa, misalnya karena databasenya tidak
ada di panel, tidak ada yang diubah. Backup ini tetap ada di **Backup** sampai Anda hapus. Untuk kembali, pilih **Pulihkan** di menu website.

**WordPress tidak bisa dibuka setelah perubahan?** Buka website itu di menu **WordPress**. Di sana disebutkan plugin atau tema
yang merusaknya, dan Anda bisa mematikannya dari situ.

### WordPress di server lain

**WordPress → Server lain** mengelola website yang tidak berjalan di server ini. Website harus memakai HTTPS. Pilih
**Hubungkan website**:

- **Kode koneksi**: unduh plugin dari sana, pasang dan aktifkan di WordPress, buka **Pengaturan → KitePanel**, buat kode,
  lalu tempel di panel. Kode berlaku sekali, selama 30 menit.
- **Masuk**: isi login administrator. Panel masuk sekali, memasang plugin, lalu melupakan passwordnya. Jika memakai
  verifikasi dua langkah, captcha, atau plugin keamanan, gunakan kode koneksi.

Setelah itu Anda bisa masuk, memperbarui, serta mengelola plugin dan tema seperti website sendiri. **Tidak ada backup
sebelum perubahan**, karena filenya di server lain: buat dulu di sana. **Putuskan** hanya mengeluarkan website dari daftar.
Koneksi juga bisa diakhiri dari WordPress, di **Pengaturan → KitePanel**.

## SSL (HTTPS)

Buka website, pilih **SSL**, lalu minta sertifikatnya. Gratis (Let's Encrypt) dan diperpanjang otomatis.

- **HTTP (file)** bisa dipakai jika domain sudah mengarah ke server ini dan port 80 terbuka.
- **DNS (wildcard)** juga mencakup semua subdomain. Perlu API token dari penyedia DNS.

Setelah itu nyalakan **Paksa HTTPS**.

## Database

**Database → Buat database**. Kosongkan kata sandi agar dibuatkan yang kuat. Isikan ini di website Anda:

| Pengaturan | Nilai |
|---|---|
| Host | `localhost` (MariaDB, MySQL) atau `127.0.0.1` (PostgreSQL) |
| Database, user, kata sandi | seperti yang tampil setelah dibuat; kata sandi bisa dilihat lagi nanti |

**phpMyAdmin** di samping database membukanya tanpa login lagi. Pasang phpMyAdmin dari App Store, lalu atur akses
webnya sekali di halaman **Database**.

## File dan FTP

**File** untuk mengunggah, mengedit, mengompres, dan mengekstrak file langsung di browser.

Untuk program seperti FileZilla, buat akun di menu **FTP** lalu hubungkan dengan **SFTP** dan port SSH server. Akun itu
hanya melihat folder yang Anda pilih. FTP biasa hanya untuk perangkat lama dan perlu Pure-FTPd dari App Store.

## Email

1. Tanyakan ke penyedia server apakah **port 25 keluar** terbuka; banyak yang memblokirnya. **Email → Tes port 25**
   memeriksanya.
2. Pasang **mail server** dari App Store, lalu **Email → Tambah domain**.
3. Pasang DNS record yang ditampilkan (MX, SPF, DKIM, DMARC), dan reverse DNS (PTR) di penyedia server.
   **Periksa lagi** menunjukkan apa yang masih kurang. Tanpa ini, email Anda masuk spam.
4. **Ambil sertifikat** untuk nama mail server.
5. Tambahkan kotak surat. **Terbitkan webmail** membuat email bisa dibuka dari browser.

Di aplikasi email: IMAP port 993 dan SMTP port 465, keduanya SSL/TLS. Username-nya alamat email lengkap.

## Backup

- **Backup sekarang** punya tiga pilihan: **Penuh** (seluruh server), **Website**, dan **Data panel**. Untuk website, centang
  yang ikut dibackup: database, pengaturan (cron, login, WAF), sertifikat SSL, dan volume Docker. Semuanya jadi satu file.
- **Tambah jadwal** mengulanginya harian atau mingguan dan menyimpan yang terbaru.
- **Penyimpanan off-site** mengirim salinan ke penyimpanan S3 atau server lain. Buat passphrase dan simpan di tempat
  aman: tanpa itu salinannya tidak bisa dibuka.
- **Pulihkan** mengganti file atau database yang ada sekarang dengan isi backup. Website atau database yang sudah dihapus
  dibuat lagi dengan login lamanya, jadi langsung jalan tanpa pengaturan manual.
- **Unggah backup** hanya meminta filenya: backup KitePanel atau Plesk, file website dari hosting lain (`.tar.gz`, `.zip`), atau
  dump database (`.sql`, `.sql.gz`, `.dump`). Panel mengenali isinya sendiri; lalu pilih **Pulihkan** di daftar.

### Pindah dari cPanel

**Backup → Impor dari cPanel** menyalin website langsung dari server cPanel lewat SSH.

1. Isi alamat server dan login SSH: `root` untuk semua akun, atau satu nama pengguna cPanel.
2. Cocokkan host key yang ditampilkan panel dengan yang ada di server Anda, lalu hubungkan.
3. Pilih akunnya, centang website, lalu pilih **Impor**.

Setiap website menjadi website baru di sini, lengkap dengan file dan database MySQL. WordPress dan Laravel diarahkan ke
database baru; untuk aplikasi lain, ubah sendiri login database di konfigurasinya. Tidak ada yang diubah di server cPanel,
jadi Anda bisa memeriksa semuanya di sini sebelum memindahkan DNS domain. Email, DNS, cron job, akun FTP, dan database
PostgreSQL ditampilkan tetapi tidak disalin. Loginnya tidak disimpan.

Backup yang belum pernah dipulihkan belum tentu berfungsi. Coba sekali pada salinan website.

## Keamanan

**Keamanan** dibuka dengan skor dan hal yang perlu didahulukan.

- **Risiko**: hal yang bisa diperbaiki, sebagian dengan satu klik. Abaikan yang tidak berlaku untuk Anda.
- **Malware**: mencari file dan program berbahaya, manual atau terjadwal. Tidak ada yang dihapus otomatis; pindahkan
  file ke karantina, dan kembalikan jika ternyata aman. ClamAV opsional dan butuh memori lebih.
- **Firewall**, **SSH**, dan **Fail2ban**: siapa yang boleh terhubung. Setelah mengubah SSH, tes login baru sebelum
  menutup jendela lama.

**WAF** memblokir serangan ke website. Nyalakan per website di **WAF → Website**. Jika ada yang salah terblokir, buka
request-nya di **Blokade** lalu pilih **Izinkan IP ini** atau **Izinkan halaman ini**.

## Monitoring dan peringatan

**Monitoring** menampilkan seberapa sibuk server. Tarik di atas grafik untuk memperbesar.

**Lonceng** di bilah atas menampilkan peringatan dan tugas yang selesai dalam 7 hari terakhir, langsung saat terjadi. Klik
salah satunya untuk membaca lebih lanjut.

**Pengaturan → Notifikasi** mengirim peringatan lewat email, Telegram, atau webhook, misalnya saat disk hampir penuh,
sebuah layanan mati, atau sertifikat akan habis. **Pemeriksaan uptime** (cari dengan Ctrl+K) mengecek apakah website
Anda merespons.

## Claude

Klik tombol Claude di bilah atas agar Claude bisa membantu mengelola server. Pilih **Hanya baca**,
**Kelola**, atau **Akses penuh**, lalu ikuti langkah untuk Claude Code atau claude.ai. Titik pada tombol
menunjukkan status koneksi: abu-abu belum terhubung, kuning menunggu, hijau terhubung, merah kedaluwarsa.
Yang dilakukan Claude ditandai di log aktivitas. Untuk claude.ai, tekan **Siapkan untuk claude.ai** sekali:
panel membuat nama dan SSL-nya, dan alamat itu dikelola di dialog yang sama. Claude Code bisa langsung dipakai.
Selama AI bekerja, panel menampilkan bingkai, apa yang sedang dikerjakan, dan tombol **Hentikan**. Selengkapnya di [panduan Claude](MCP.md) (bahasa Inggris).

## Pengguna

| Peran | Boleh |
|---|---|
| Pemilik, admin | semuanya |
| Developer | mengubah website yang Anda tugaskan, dengan database, file, dan cron-nya |
| Peninjau | melihat saja |

Beri setiap orang akun sendiri; **Log → Aktivitas panel** mencatat siapa melakukan apa.

## Jika ada masalah

| Masalah | Coba |
|---|---|
| Website menampilkan halaman lain atau tidak terbuka | Apakah domain mengarah ke server ini? Apakah website aktif? |
| 502 Bad Gateway | **Log → Error** di website. Untuk aplikasi: apakah berjalan, dan di port yang benar? |
| 403 di website | Apakah ada file `index` di document root? Apakah diblokir **WAF** atau perlindungan kata sandi? |
| Sertifikat gagal dibuat | Tunggu sampai DNS mengarah ke sini, dan buka port 80 di penyedia server |
| "Error establishing a database connection" | Cocokkan nama, user, dan kata sandi dengan menu **Database** |
| Disk penuh | **Bersihkan** di bilah atas, dan simpan lebih sedikit backup |
| Tugas gagal | Buka di **Aktivitas**: baris terakhir menjelaskan sebabnya |
| Panel atau layanan bermasalah | **Perbaikan** di bilah atas mencari masalah dan memperbaikinya |

Panel sama sekali tidak bisa dibuka? Masuk lewat SSH dan jalankan `sudo kitepanel`
([daftar perintah](ADMIN-GUIDE.md#recovery)).
