package main

// createNoWindowFlag adalah CREATE_NO_WINDOW Windows: proses anak
// (cloudflared, proyek, pip/npm/composer, taskkill, netsh) berjalan
// tanpa jendela konsol yang terlihat. Output tetap tertangkap lewat
// pipe ke log aplikasi — jendela hitam kosong seperti yang muncul
// untuk cloudflared di v3.0.2 tidak akan tampil lagi.
// Didefinisikan di file tanpa build tag agar bisa diuji dari Linux.
const createNoWindowFlag uint32 = 0x08000000

// hiddenWindowCreationFlags: CreationFlags SysprocAttr Windows untuk
// semua proses anak WahidHost Pro.
func hiddenWindowCreationFlags() uint32 {
	return createNoWindowFlag
}
