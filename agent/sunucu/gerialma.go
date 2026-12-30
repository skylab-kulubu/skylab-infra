package sunucu

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/skylab-kulubu/skylab-infra/agent/plan"
	"github.com/skylab-kulubu/skylab-infra/agent/politika"
	"github.com/skylab-kulubu/skylab-infra/agent/rapor"
	"github.com/skylab-kulubu/skylab-infra/agent/veritabani"
)

// GeriAlmaKomutlari yarım kalan yayında sorumlunun sırayla izleyeceği adımların tam halidir: GeriAlma'nın satırları public
// rapora girer ve kısadır; bu metin tam özetleri, onarım komutlarını ve dökümün yerini taşır, yalnız sunucuda durur.
// neden ve donus ajanın kendi sonucudur. Veritabanı ortak kilit altında bir kez daha okunur; ajan hiçbir şey onarmaz.
// dokum alınmadıysa nil, kapat kurtarma işaretinin yoludur.
func (d *Denetci) GeriAlmaKomutlari(ctx context.Context, u politika.Urun, p plan.Urun, neden string, donus Donus, dokum *veritabani.Dokum, kapat string) string {
	var b strings.Builder
	yaz := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	yaz("%s yayını yarım kaldı. Ajan bu ürüne yeniden dokunmaz.", u.Ad)
	yaz("Neden: %s", neden)
	yaz("Komutlar bu sunucuda, root kabukta, sırayla. Biri beklenen yanıtı vermezse sonrakine geçilmez.")
	yaz("")
	yaz("  yayınlanan özet  %s@%s", u.Imaj, p.HedefOzet)
	yaz("  yayından önceki  %s@%s", u.Imaj, p.OncekiOzet)
	yaz("")
	yaz("1) GÖÇ KAYDI")
	for _, s := range d.onarim(ctx, u, p) {
		yaz("   %s", s)
	}
	yaz("")
	kapan := func(isaret string) { yaz("     (umask 077; echo %s > '%s')", isaret, kapat) }
	// Site yanıtı hangi imajın koştuğunu söylemez, servis tanımı da: güncelleme yarıda kaldıysa tanım yeni özettedir,
	// görevler eskisini koşar.
	denetim := func(ozet string) {
		yaz("   Koşan görevler (beklenen: her satırda %s ve Running):", ozet)
		yaz("     docker service ps --no-trunc --filter desired-state=running --format '{{.Image}}  {{.CurrentState}}' '%s'", u.Uygulama)
		if u.Saglik == "" {
			yaz("   Ürünün dış adresi yok, siteye bakılmaz. Görevlerin sağlığı (beklenen: her satırda healthy, en az bir satır):")
			yaz("     docker ps --filter 'label=com.docker.swarm.service.name=%s' --format '{{.Names}}  {{.Status}}'", u.Uygulama)
			return
		}
		yaz("   Site (beklenen yanıt: %d):", u.SaglikKod)
		yaz("     curl -sS -o /dev/null -w '%%{http_code}\\n' '%s'", u.Saglik)
	}
	saglam, saglamsa := "site beklenen yanıtta", "site beklenen yanıttaysa"
	if u.Saglik == "" {
		saglam, saglamsa = "görevler healthy", "healthy ise"
	}
	yarimIndeks := d.yarimIndeks(ctx, u, p)
	const kapanma = "3) KAYDIN KAPANMASI (kapanmadan yeni bir yayın başlamaz)"
	switch donus {
	case DonusVar:
		yaz("2) ÖNCEKİ İMAJ")
		yaz("   Dokploy, %s, Docker Image alanı tam olarak şu olur (production etiketi yazılmaz, o yeni imajı gösterir):", u.Ad)
		yaz("     %s@%s", u.Imaj, p.OncekiOzet)
		yaz("   Alandaki özet ne bu ne de yeni özet (%s) ise araya başka bir yayın girmiştir: değiştirilmez.", rapor.KisaOzet(p.HedefOzet))
		yaz("   Kaydedilir, sonra Deploy. Göçler geri alınmaz.")
		if p.Gocler != nil && p.Gocler.OncekiAcilir {
			yaz("   Önceki imajın yeni şemayla açıldığı yayından önce kaynağından doğrulandı.")
		} else {
			yaz("   Önceki imajın yeni şemayla açılıp açılmadığı doğrulanmadı: önce ürün deposundaki göç belgesine bakılır.")
		}
		denetim(p.OncekiOzet)
		if len(yarimIndeks) > 0 && u.Veritabani.Kayit == politika.KayitSurumSatiri {
			yaz("   Yarım kalan indeks: ancak koşan görevlerin hepsi önceki özetteyken yeniden sorulur, o zaman göçü yeniden deneyen yoktur:")
			yaz("   %s", sqlKomutu(u, yarimIndeksSorgusu))
			yaz("   Yanıtta adı yoksa geçerlidir, düşürülmez. Varsa düşürülür, yoksa sonraki yayın kapıda durur (beklenen yanıt: DROP INDEX):")
			for _, ad := range yarimIndeks {
				yaz("   %s", sqlKomutu(u, "DROP INDEX CONCURRENTLY IF EXISTS "+ad+";"))
			}
		}
		yaz("")
		yaz(kapanma)
		kapan("geri-donuldu")
		if u.Veritabani.Duzen != politika.GocAyriIs {
			yaz("   Onarımdan sonra yeni imaj kendiliğinden açıldıysa (koşan görevlerin hepsi %s, %s) 2. adım atlanır,", rapor.KisaOzet(p.HedefOzet), saglam)
			yaz("   geri-donuldu yerine tamamlandi yazılır.")
		}
		yaz("   Geri dönüldüyse production dalı için toplu yayın geri_al ile çalıştırılır.")
	case DonusGoc:
		yaz("2) ÖNCEKİ İMAJ KOŞUYOR, DAĞITIM YOK")
		yaz("   Göçler dağıtımdan önce, yeni imajın tek seferlik kabında uygulanıyordu; yeni imaj servise hiç verilmedi.")
		yaz("   Dokploy, %s, Docker Image alanı bu olmalı, Deploy'a basılmaz:", u.Ad)
		yaz("     %s@%s", u.Imaj, p.OncekiOzet)
		denetim(p.OncekiOzet)
		yaz("   Göç kabı koşmuyor olmalı (beklenen: boş yanıt):")
		yaz("     docker ps -q --filter 'name=^/%s$'", politika.GocKabi(u.Ad))
		yaz("   Sahip girişini ajan kapatır ve kapatamazsa ayrıca haber verir. Kapalı olmalı (yanıtta: Cannot login):")
		yaz("   %s", sqlKomutu(u, `\du `+u.Veritabani.SahipRolu))
		yaz("")
		yaz(kapanma)
		kapan("geri-donuldu")
		yaz("   Göçler geri alınmaz. Düzeltme main'e girer ve yeni bir toplu yayınla çıkar; kalan göçleri o yayın uygular.")
	case DonusAraya:
		yaz("2) ARAYA BAŞKA BİR YAYIN GİRMİŞ OLABİLİR, DAĞITIM YOK")
		yaz("   Göçler dağıtımdan önce uygulanıyordu. Ajan yeni imajı dağıtmadı, başkasının yazdığı imaj alanının üstüne yazmadı.")
		yaz("   Kendi bıraktığı değer:")
		yaz("     %s@%s", u.Imaj, p.OncekiOzet)
		yaz("   Dokploy, %s, Docker Image alanı başkaysa onu yapan yayınını bitirir, üstüne yazılmaz. Aynıysa Deploy'a basılmaz.", u.Ad)
		denetim("o yayının özeti, alan değişmediyse " + p.OncekiOzet)
		yaz("   Alan aynıysa ve görevler sağlıklı değilse önceki imajın günlüğüne bakılır; bu yayının imajı sunucuda hiç açılmadı:")
		yaz("     docker service logs --tail 100 '%s'", u.Uygulama)
		yaz("")
		yaz(kapanma)
		kapan("geri-donuldu")
		yaz("   Göçler geri alınmaz. Bu yayın hâlâ gerekiyorsa toplu yayın baştan çalıştırılır; uygulanmış göç yeniden koşmaz.")
	case DonusBaskaAlan:
		yaz("2) ARAYA BAŞKA BİR YAYIN GİRMİŞ")
		yaz("   Dokploy, %s, Docker Image alanında ajan şu ikisinden başka bir değer gördü:", u.Ad)
		yaz("     %s@%s", u.Imaj, p.OncekiOzet)
		yaz("     %s@%s", u.Imaj, p.HedefOzet)
		yaz("   Üstüne yazmadı, sıradaki dağıtımı silmedi. O yayını yapan bitirir.")
		denetim("o yayının özeti")
		yaz("   O yayın bitirilmeyecekse alana yukarıdaki ilk değer yazılır, kaydedilir, sonra Deploy. Göçler geri alınmaz.")
		if p.Gocler.Var() && !p.Gocler.OncekiAcilir {
			yaz("   Önceki imajın yeni şemayla açılıp açılmadığı doğrulanmadı: önce ürün deposundaki göç belgesine bakılır.")
		}
		yaz("")
		yaz(kapanma)
		kapan("geri-donuldu")
		yaz("   Bu yayın hâlâ gerekiyorsa toplu yayın baştan çalıştırılır.")
	default:
		yaz("2) İMAJ ALANINA DOKUNULMAZ")
		yaz("   Neden: %s.", donus)
		denetim(p.HedefOzet)
		yaz("")
		yaz(kapanma)
		yaz("   Koşan görevlerin hepsi yeni özette ve %s:", saglamsa)
		kapan("tamamlandi")
		if donus == DonusUlasilmaz {
			yaz("   Bağlantı hâlâ kurulamıyorsa kayıt açık kalır, kesintinin bitmesi beklenir. Başka bir kod gelirse ya da görevler yeni")
			yaz("   özette değilse ajanın kararı bu durum için verilmedi: önceki imaja dönmek ayrı bir karardır.")
		} else {
			yaz("   Biri tutmuyorsa kayıt başarısız kapanır; düzeltme main'e girer ve toplu yayınla, düzeltme işaretiyle çıkar:")
			kapan("geri-donuldu")
		}
	}
	yaz("")
	yaz("YAYIN ÖNCESİ DÖKÜM (geri almanın parçası değildir: yüklemek yayından sonraki bütün veriyi siler)")
	if dokum == nil {
		yaz("   bu kayıtta döküm yok")
		return b.String()
	}
	yaz("   %s", dokum.Yol)
	yaz("   %s, %d bayt, sha256 %s", dokum.Zaman.UTC().Format(time.RFC3339), dokum.Boyut, dokum.SHA256)
	yaz("   Şifresini açan age anahtarı sunucuda yoktur, parola yöneticisindedir. Çözülen döküm diske yazılmaz. Sağlamlığı:")
	yaz("     read -rs K      (anahtar yapıştırılır, Enter; ekranda görünmez)")
	yaz("     age -d -i <(printf '%%s\\n' \"$K\") '%s' | %s pg_restore -l | grep -c 'TABLE DATA'", dokum.Yol, kapKomutu(u.Ortam, "-i "))
	yaz("     unset K")
	return b.String()
}

// kapKomutu ürünün ortamındaki Postgres kabında komut koşar. Ortam tanınmıyorsa başka bir ortamın kabı yazılmaz: komut
// hiçbir kabı bulamaz ve hata verir.
func kapKomutu(ortam, secenek string) string {
	onek, err := politika.PostgresKabi(ortam)
	if err != nil {
		onek = "postgres-kabi-bilinmiyor"
	}
	return fmt.Sprintf(`docker exec %s"$(docker ps -q --filter name=%s)"`, secenek, onek)
}

func sqlKomutu(u politika.Urun, sql string) string {
	return fmt.Sprintf(`  %s sh -c 'PGPASSWORD="$POSTGRES_PASSWORD" exec psql -X -v ON_ERROR_STOP=1 -U "${POSTGRES_USER:-postgres}" -d %s -c "%s"'`,
		kapKomutu(u.Ortam, ""), u.Veritabani.Ad, sql)
}

// onarim göç kaydının durumuna göre yapılacaklardır.
func (d *Denetci) onarim(ctx context.Context, u politika.Urun, p plan.Urun) []string {
	vt := u.Veritabani
	if vt.Kayit.SatirBasina() {
		return d.satirOnarimi(ctx, u, p)
	}
	bak := []string{"Kayda bakmak için:", sqlKomutu(u, "SELECT version, dirty FROM "+vt.GocTablosu+";")}
	sor := func(neden string) []string {
		return append([]string{neden, "Kayıt dirty görünüyorsa onarım ürün deposundaki göç belgesindedir; elle hesaplanmadan başka adıma geçilmez."}, bak...)
	}
	k, err := d.GocKaydi(ctx, u)
	switch {
	case err != nil || k == nil || p.Gocler == nil:
		return sor("Göç kaydı okunamadı.")
	case k.KilitTutan > 0:
		return sor(fmt.Sprintf("Kayıt %s ve göç hâlâ sürüyor. Bitmeden hiçbir şey yapılmaz; iki dakika sonra yeniden bakılır.", k.Surum))
	case !k.Kirli:
		kalan, err := p.Gocler.Kalan(k.Surum, nil)
		if err != nil {
			return sor(fmt.Sprintf("Kayıt %s ve temiz ama plana uymuyor: %v.", k.Surum, err))
		}
		return d.temizKayit(ctx, u, p.Gocler, *k, len(kalan), sor)
	}
	liste := slices.DeleteFunc(p.Gocler.Liste(), func(x plan.Goc) bool { return x.KaynaktaYok })
	n := slices.IndexFunc(liste, func(x plan.Goc) bool { return x.Surum == k.Surum })
	if n < 0 {
		return sor("Göç " + k.Surum + " yarıda kalmış (dirty) ama bu yayının göçlerinden değil.")
	}
	x, err := d.Goc.Veritabani.Indeksler(ctx, vt.Ad)
	bitmis, derr := d.Goc.Veritabani.Dogrula(ctx, vt.Ad, liste[n].Dogrulama)
	switch {
	case err != nil || derr != nil:
		return sor("Göç " + k.Surum + " yarıda kalmış (dirty); ne kadarının uygulandığı okunamadı.")
	case x.Kurulan > 0:
		return sor(fmt.Sprintf("Göç %s yarıda kalmış (dirty) ama %d indeks kurulumu hâlâ sürüyor. Bitmeden hiçbir şey yapılmaz.", k.Surum, x.Kurulan))
	}
	hedef := p.Gocler.EnGeri()
	if n > 0 {
		hedef = liste[n-1].Surum
	}
	l := []string{"Göç " + k.Surum + " yarıda kalmış (dirty). Onarılmadan hiçbir imaj açılmaz; aynı gün, gece sır yenilemesinden önce biter:",
		"yenileme servisi yeniden başlatır."}
	if bitmis && len(x.Gecersiz) == 0 {
		hedef = k.Surum
		l = append(l, "Göçün nesneleri yerinde, yalnız kaydı kapanmamış: kayıt kendi sürümünde temizlenir.")
	} else {
		neden := "Göçün nesneleri yerinde değil"
		if bitmis { // Doğrulama sorgusu yalnız indeksin adına bakıyor olabilir.
			neden = "Doğrulama sorgusu geçiyor ama göçün indeksi yarım kalmış"
		}
		l = append(l, neden+": kayıt bir önceki göçe çekilir. Birden çok deyimli bir göçün bir bölümü kalmış",
			"olabilir; kaydı değiştirmeden önce göç dosyasındaki öbür nesnelere de bakılır.")
		for _, ad := range x.Gecersiz {
			l = append(l, "Yarım kalan indeks "+ad+" düşürülür, göç onu yeniden kurar (beklenen yanıt: DROP INDEX):", sqlKomutu(u, "DROP INDEX CONCURRENTLY IF EXISTS "+ad+";"))
		}
	}
	l = append(l, "Kayıt onarılır (beklenen yanıt: UPDATE 1):",
		sqlKomutu(u, fmt.Sprintf("UPDATE %s SET version = %s, dirty = false WHERE version = %s AND dirty;", vt.GocTablosu, hedef, k.Surum)))
	if vt.Duzen == politika.GocAyriIs { // hiçbir imaj göçü kendiliğinden yeniden denemez
		return append(l, "Yeniden bakılır, dirty yanıtı f olmalı:", bak[1])
	}
	l = append(l, "Kayıt temizlenince Docker yeni imajı kendiliğinden yeniden açıp göçü bir daha deneyebilir. 2. adımdan önce yeniden bakılır,",
		"dirty yanıtı f olmalı:", bak[1])
	return l
}

const yarimIndeksSorgusu = "SELECT indexrelid::regclass FROM pg_index WHERE NOT indisvalid;"

// yarimIndeks yayının uygulanmamış göçü varken duran tamamlanmamış indekslerdir; okunamazsa boş.
func (d *Denetci) yarimIndeks(ctx context.Context, u politika.Urun, p plan.Urun) []string {
	k, err := d.GocKaydi(ctx, u)
	if err != nil || k == nil || p.Gocler == nil || !u.Veritabani.Kayit.SatirBasina() {
		return nil
	}
	if kalan, err := p.Gocler.Kalan(k.Surum, k.Uygulanan); err != nil || len(kalan) == 0 {
		return nil
	}
	x, err := d.Goc.Veritabani.Indeksler(ctx, u.Veritabani.Ad)
	if err != nil {
		return nil
	}
	return x.Gecersiz
}

// satirOnarimi göç başına satır tutan araçta yapılacaklardır. O araçta düşen göçün kaydı olmaz ve kayıt elle değiştirilmez:
// Postgres göçün işlemini geri alır, araç onu bir sonraki koşusunda baştan dener. Geride yalnız işlem dışında kurulan bir
// indeksin tamamlanmamış hali kalabilir.
func (d *Denetci) satirOnarimi(ctx context.Context, u politika.Urun, p plan.Urun) []string {
	vt := u.Veritabani
	sutun := "version"
	if vt.Kayit == politika.KayitDosyaAdi {
		sutun = "name"
	}
	sor := func(neden string) []string {
		return []string{neden, "Kayıt elle değiştirilmez; nedeni anlaşılmadan başka adıma geçilmez.",
			"Son kayıtlara bakmak için:", sqlKomutu(u, "SELECT "+sutun+", applied_at FROM "+vt.GocTablosu+" ORDER BY "+sutun+" DESC LIMIT 10;")}
	}
	k, err := d.GocKaydi(ctx, u)
	switch {
	case err != nil || k == nil || p.Gocler == nil:
		return sor("Göç kaydı okunamadı.")
	case k.KilitTutan > 0:
		return sor(fmt.Sprintf("Son kayıt %s ve göç hâlâ sürüyor. Bitmeden hiçbir şey yapılmaz; iki dakika sonra yeniden bakılır.", k.Surum))
	}
	kalan, err := p.Gocler.Kalan(k.Surum, k.Uygulanan)
	if err != nil {
		return sor(fmt.Sprintf("Kayıt plana uymuyor: %v.", err))
	}
	if len(kalan) == 0 {
		return d.temizKayit(ctx, u, p.Gocler, *k, 0, sor)
	}
	ilk := kalan[0]
	eksik, eerr := d.eksikNesne(ctx, vt, p.Gocler, *k)
	yerinde, derr := d.Goc.Veritabani.Dogrula(ctx, vt.Ad, ilk.Dogrulama)
	x, err := d.Goc.Veritabani.Indeksler(ctx, vt.Ad)
	switch {
	case errors.Join(eerr, derr, err) != nil:
		return sor("Göç " + ilk.Surum + " kayıtta yok; geride ne bıraktığı okunamadı.")
	case x.Kurulan > 0:
		return sor(fmt.Sprintf("Göç %s kayıtta yok ama %d indeks kurulumu hâlâ sürüyor. Bitmeden hiçbir şey yapılmaz.", ilk.Surum, x.Kurulan))
	case len(eksik) > 0:
		return sor(fmt.Sprintf("Şu göçler kayıtlı ama nesneleri yerinde değil: %s. Göç aracı onları yeniden uygulamaz.", strings.Join(eksik, ", ")))
	case yerinde && len(x.Gecersiz) == 0:
		return sor(fmt.Sprintf("Göç %s kayıtta yok ama nesneleri yerinde: araç kaydı yazamadan kesilmiş olabilir.", ilk.Surum))
	}
	l := []string{fmt.Sprintf("Yayının uygulanmamış göçü: %d, ilki %s. Bu araç düşen göçü kaydetmez: kayıt onarımı yoktur, uygulanan göçler kalır.", len(kalan), ilk.Surum)}
	if len(x.Gecersiz) > 0 {
		// Göçü yeniden deneyen koşu indeksi bu arada tamamlamış olabilir; kayıtlı göç onu bir daha kurmaz.
		l = append(l, "Tamamlanmamış indeks: "+strings.Join(x.Gecersiz, ", ")+". Bu adımda düşürülmez.")
		if vt.Kayit == politika.KayitSurumSatiri {
			l = append(l, "Araç onu göçün sonraki denemesinde kendisi düşürüp yeniden kurar. Hâlâ yarım olanlar (0 rows: hepsi geçerli):")
		} else {
			l = append(l, "Bu aracın göçleri işlem içinde koşar, böyle bir indeks bırakmaz: kimin bıraktığı anlaşılmadan dokunulmaz. Şimdiki hali:")
		}
		l = append(l, sqlKomutu(u, yarimIndeksSorgusu))
	}
	if vt.Duzen == politika.GocAyriIs {
		return l
	}
	return append(l, "Yeni imaj koştuğu sürece Docker onu yeniden açar ve göç baştan denenir. Gece sır yenilemesi de servisi yeniden başlatır:",
		"adımlar aynı gün, ondan önce biter.")
}

// eksikNesne kayda göre uygulanmış olup nesneleri yerinde olmayan göçlerdir. Hatada ilk eleman okunamayan göçtür.
func (d *Denetci) eksikNesne(ctx context.Context, vt politika.Veritabani, g *plan.Gocler, k veritabani.GocKaydi) (eksik []string, err error) {
	for _, x := range g.Liste() {
		if x.KaynaktaYok || !k.Uygulandi(x.Surum) {
			continue
		}
		yerinde, err := d.Goc.Veritabani.Dogrula(ctx, vt.Ad, x.Dogrulama)
		if err != nil {
			return []string{x.Surum}, err
		}
		if !yerinde {
			eksik = append(eksik, x.Surum)
		}
	}
	return eksik, nil
}

// temizKayit kaydı temiz veritabanında uygulanmış göçlerin nesnelerine de bakar: göç aracı kaydı doğru görünen bir göçü
// yeniden uygulamaz, eksik nesne ancak elle tamamlanır.
func (d *Denetci) temizKayit(ctx context.Context, u politika.Urun, g *plan.Gocler, k veritabani.GocKaydi, kalan int, sor func(string) []string) []string {
	vt := u.Veritabani
	surum := k.Surum
	eksik, err := d.eksikNesne(ctx, vt, g, k)
	if err != nil {
		return sor(fmt.Sprintf("Kayıt %s ve temiz ama göç %s doğrulanamadı.", surum, eksik[0]))
	}
	x, err := d.Goc.Veritabani.Indeksler(ctx, vt.Ad)
	if err != nil {
		return sor(fmt.Sprintf("Kayıt %s ve temiz ama indeksler okunamadı.", surum))
	}
	var l []string
	switch {
	case x.Kurulan > 0:
		return sor(fmt.Sprintf("Kayıt %s ve temiz ama bir indeks hâlâ kuruluyor: bitmesi beklenir.", surum))
	case len(eksik) > 0:
		l = sor(fmt.Sprintf("Kayıt %s ve temiz ama şu göçlerin nesneleri yerinde değil: %s. Göç aracı onları yeniden uygulamaz.",
			surum, strings.Join(eksik, ", ")))
	default:
		l = []string{"Kayıt " + surum + " ve temiz: göçler bu sürüme kadar uygulanmış ve öyle kalır."}
	}
	for _, ad := range x.Gecersiz {
		l = append(l, "Yarım kalan indeks "+ad+" yerinde yeniden kurulur (beklenen yanıt: REINDEX):",
			sqlKomutu(u, "REINDEX INDEX CONCURRENTLY "+ad+";"))
	}
	if len(x.Gecersiz)+len(eksik) == 0 {
		l = append(l, fmt.Sprintf("Yayının uygulanmamış göçü: %d. Onarım gerekmez.", kalan))
	}
	return l
}
