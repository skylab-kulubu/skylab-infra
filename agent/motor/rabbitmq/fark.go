package rabbitmq

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// neden motorun durduğu bir sapmadır. Acik herkese açık özete gidebilir: yalnız depoda yazılı adları ve sayıları taşır.
// Ayrinti broker'da bulunan adları taşır ve sunucu günlüğünde kalır.
type neden struct{ Acik, Ayrinti string }

// fark canlıyı istenen duruma getirecek değişikliklerdir. Hepsi eklemedir; silme yalnız Silinecek'tekilerdir.
type fark struct {
	// Topoloji eksik nesneler ve deseni genişleyen policy'lerdir (yeni halleriyle).
	Topoloji  topoloji   `json:"topoloji"`
	Konular   []konuIzni `json:"konu_izinleri"`
	Izinler   []izin     `json:"izinler"`
	Silinecek silinecek  `json:"silinecek"`
	// Genisleyenler değişen desenlerin eski halidir: onay eskisini de bağlar.
	Genisleyenler struct {
		Policyler []policy   `json:"policies"`
		Konular   []konuIzni `json:"konu_izinleri"`
		Izinler   []izin     `json:"izinler"`
	} `json:"onceki"`

	silmeler []string // silmelerin public anlatımı; özette en başta, hepsi yazılır
	satirlar []string // öteki değişikliklerin public anlatımı
	bekleyen []string // broker'da henüz açılmamış servis girişleri, servis başına bir satır
	nedenler []neden  // boş değilse motor durur
}

func (f *fark) bos() bool { return len(f.silmeler)+len(f.satirlar) == 0 }

func (f *fark) satir(bicim string, a ...any) {
	f.satirlar = append(f.satirlar, fmt.Sprintf(bicim, a...))
}

// Silmenin public satırı. Rapor süzgeci onu gizleyecekse tanım reddedilir (denetim): silme hep görünür.
func bagSilme(b bag) string {
	return fmt.Sprintf("bağ SİLİNİR: %s → %s [%s]", bol(b.Kaynak), bol(b.Hedef), bol(b.Anahtar))
}

func kuyrukSilme(ad string) string { return "kuyruk SİLİNİR: " + bol(ad) }

func (f *fark) dur(acik, ayrinti string) { f.nedenler = append(f.nedenler, neden{acik, ayrinti}) }

// fazla adları sıralar: planın özeti broker'ın listeleme sırasına bağlı olmasın.
func (f *fark) fazla(ne string, adlar []string) {
	slices.Sort(adlar)
	if len(adlar) > 0 {
		f.dur(fmt.Sprintf("tanımda olmayan %s: %d", ne, len(adlar)), strings.Join(adlar, ", "))
	}
}

// bol uzun adı public özette okunur parçalara böler: rapor 24 karakterden uzun tek parçayı ve "*" işaretini göstermez.
// Adlarda boşluk olmadığı için bölme belli olur.
func bol(ad string) string {
	const enUzun = 24
	var l []string
	for _, p := range strings.Split(strings.ReplaceAll(ad, "*", "[her]"), "[her]") {
		var b strings.Builder
		for len(p) > enUzun {
			i := strings.LastIndexAny(p[:enUzun], "._-") + 1
			if i == 0 {
				i = enUzun
			}
			b.WriteString(p[:i] + " ")
			p = p[i:]
		}
		l = append(l, b.String()+p)
	}
	return strings.Join(l, "[her]")
}

func bolHepsi(adlar []string) string {
	const enCok = 3
	l := make([]string, 0, enCok)
	for _, a := range adlar[:min(len(adlar), enCok)] {
		l = append(l, bol(a))
	}
	s := strings.Join(l, ", ")
	if n := len(adlar) - enCok; n > 0 {
		s += fmt.Sprintf(" ve %d nesne daha", n)
	}
	if s == "" {
		return "bugün yok"
	}
	return s
}

// uygunDesen RabbitMQ'da boş izin deseni de "hiçbiri" demektir.
func uygunDesen(d string) string {
	if d == "" {
		return hicbiri
	}
	return d
}

// adliFark adıyla tanınan nesneleri karşılaştırır: eksikler, özelliği farklı olanlar ve tanımda olmayanlar.
func adliFark[T any](istenen, canli []T, ad func(T) string) (eksik []T, farkli, fazla []string) {
	c := map[string]T{}
	for _, x := range canli {
		c[ad(x)] = x
	}
	for _, x := range istenen {
		y, var_ := c[ad(x)]
		switch {
		case !var_:
			eksik = append(eksik, x)
		case anahtar(x) != anahtar(y):
			farkli = append(farkli, ad(x))
		}
		delete(c, ad(x))
	}
	return eksik, farkli, slices.Sorted(maps.Keys(c))
}

func bagAdi(b bag) string { return fmt.Sprintf("%s → %s [%s]", b.Kaynak, b.Hedef, b.Anahtar) }

// karsilastir istenen durumu canlıyla karşılaştırır. yonetim, tanımda bulunmayan ama broker'da olması beklenen yönetim
// kullanıcılarının adlarıdır (yalnız sunucuda yazılı); onlara ve izinlerine bakılmaz.
func karsilastir(t tanim, c canli, yonetim []string) *fark {
	f := &fark{}
	f.vhostlar(t, c)
	c.topoloji = c.sec(t.Vhost)
	f.topolojiFarki(t, c.topoloji)
	f.policyFarki(t.Topoloji, c.topoloji)
	f.izinFarki(t, c, yonetim)
	return f
}

// sec vhost'un nesneleridir. Broker'ın kendi nesneleri ("amq." önekli olanlar, adsız exchange ve onun bağları) dışarıda kalır.
func (t topoloji) sec(vhost string) topoloji {
	kendi := func(ad string) bool { return ad == "" || strings.HasPrefix(ad, "amq.") }
	var s topoloji
	for _, x := range t.Exchanges {
		if x.Vhost == vhost && !kendi(x.Ad) {
			s.Exchanges = append(s.Exchanges, x)
		}
	}
	for _, x := range t.Kuyruklar {
		if x.Vhost == vhost {
			s.Kuyruklar = append(s.Kuyruklar, x)
		}
	}
	for _, x := range t.Baglar {
		if x.Vhost == vhost && x.Kaynak != "" {
			s.Baglar = append(s.Baglar, x)
		}
	}
	for _, x := range t.Policyler {
		if x.Vhost == vhost {
			s.Policyler = append(s.Policyler, x)
		}
	}
	return s
}

func (f *fark) vhostlar(t tanim, c canli) {
	var baska []string
	bulundu := false
	for _, v := range c.Vhostlar {
		switch {
		case v.Ad == t.Vhost:
			bulundu = true
			if cmp.Or(v.Bilgi.KuyrukTuru, v.KuyrukTuru) != kuyrukTuru {
				f.dur("vhost'un varsayılan kuyruk türü quorum değil", "")
			}
		case v.Ad != "/":
			baska = append(baska, v.Ad)
		}
	}
	if !bulundu {
		f.dur("vhost yok; onu kurulum sihirbazı açar", "")
	}
	f.fazla("vhost", baska)
	// Operator policy, sınır, shovel ve federation nesnelerin davranışını tanımların dışından değiştirir.
	var parametreler []string
	for _, p := range c.Parametreler {
		if p.Vhost == t.Vhost {
			parametreler = append(parametreler, p.Bilesen+" "+p.Ad)
		}
	}
	f.fazla("çalışma parametresi", parametreler)
}

func (f *fark) topolojiFarki(t tanim, c topoloji) {
	ex, farkli, fazla := adliFark(t.Topoloji.Exchanges, c.Exchanges, func(x exchange) string { return x.Ad })
	f.Topoloji.Exchanges = ex
	for _, x := range ex {
		f.satir("exchange eklenir: %s", bol(x.Ad))
	}
	f.farkli("exchange", farkli)
	f.fazla("exchange", fazla)

	kuyruklar, farkli, fazla := adliFark(t.Topoloji.Kuyruklar, c.Kuyruklar, func(q kuyruk) string { return q.Ad })
	f.Topoloji.Kuyruklar = kuyruklar
	for _, q := range kuyruklar {
		f.satir("kuyruk eklenir: %s", bol(q.Ad))
	}
	f.farkli("kuyruk", farkli)

	baglar, _, _ := adliFark(t.Topoloji.Baglar, c.Baglar, func(b bag) string { return anahtar(b) })
	f.Topoloji.Baglar = baglar
	for _, b := range baglar {
		f.satir("bağ eklenir: %s → %s [%s]", bol(b.Kaynak), bol(b.Hedef), bol(b.Anahtar))
	}
	istenen, silinecek := map[string]bool{}, map[string]bool{}
	for _, b := range t.Topoloji.Baglar {
		istenen[anahtar(b)] = true
	}
	for _, b := range t.Silinecek.Baglar {
		silinecek[anahtar(b)] = true
	}
	var fazlaBag []string
	for _, b := range c.Baglar {
		switch {
		case istenen[anahtar(b)]:
		case silinecek[anahtar(b)]:
			f.Silinecek.Baglar = append(f.Silinecek.Baglar, b)
		default:
			fazlaBag = append(fazlaBag, bagAdi(b))
		}
	}
	slices.SortFunc(f.Silinecek.Baglar, func(a, b bag) int { return strings.Compare(anahtar(a), anahtar(b)) })
	for _, b := range f.Silinecek.Baglar {
		f.silmeler = append(f.silmeler, bagSilme(b))
	}
	f.fazla("bağ", fazlaBag)

	// Kuyruğun silinmesi bağlarını da siler. Bağlar ayrıca yazılmadıysa yukarıda fazla sayılır ve motor durur.
	fazla = slices.DeleteFunc(fazla, func(ad string) bool {
		sil := slices.Contains(t.Silinecek.Kuyruklar, ad)
		if sil {
			f.Silinecek.Kuyruklar = append(f.Silinecek.Kuyruklar, ad)
			f.silmeler = append(f.silmeler, kuyrukSilme(ad))
		}
		return sil
	})
	f.fazla("kuyruk", fazla)
}

func (f *fark) farkli(ne string, adlar []string) {
	for _, ad := range adlar {
		f.dur(fmt.Sprintf("%s %s: canlıdaki özellikleri tanımdakinden farklı", ne, bol(ad)), "")
	}
}

func (f *fark) policyFarki(t, c topoloji) {
	canlida := map[string]policy{}
	for _, p := range c.Policyler {
		canlida[p.Ad] = p
	}
	nesneler := t.nesneler()
	uyan := func(p policy) []string {
		re := regexp.MustCompile(p.Desen) // tanım okunurken denetlendi
		var l []string
		for _, n := range nesneler {
			if (p.Neye == n.Neye || p.Neye == neyeHepsi) && re.MatchString(n.Ad) {
				l = append(l, n.Ad)
			}
		}
		return l
	}
	for _, p := range t.Policyler {
		e, var_ := canlida[p.Ad]
		delete(canlida, p.Ad)
		if !var_ {
			f.Topoloji.Policyler = append(f.Topoloji.Policyler, p)
			f.satir("policy eklenir: %s; uyduğu: %s", bol(p.Ad), bolHepsi(uyan(p)))
			continue
		}
		desensiz := e
		desensiz.Desen = p.Desen
		if anahtar(desensiz) != anahtar(p) {
			f.farkli("policy", []string{p.Ad})
			continue
		}
		if e.Desen == p.Desen {
			continue
		}
		if g, err := genisler(e.Desen, p.Desen); err != nil || !g {
			f.dur(fmt.Sprintf("policy %s: yeni desen eskisinin eşlediği her adı eşlemiyor; desen yalnız genişler", bol(p.Ad)), "")
			continue
		}
		f.Topoloji.Policyler = append(f.Topoloji.Policyler, p)
		f.Genisleyenler.Policyler = append(f.Genisleyenler.Policyler, e)
		eski := uyan(e)
		yeni := slices.DeleteFunc(uyan(p), func(ad string) bool { return slices.Contains(eski, ad) })
		f.satir("policy genişler: %s; yeni uyduğu: %s", bol(p.Ad), bolHepsi(yeni))
	}
	f.fazla("policy", slices.Sorted(maps.Keys(canlida)))

	// Yeni ya da genişleyen bir policy, var olan bir kuyruğun davranışını değiştirmesin.
	canlidaki := c.nesneler()
	for _, n := range nesneler {
		if !slices.Contains(canlidaki, n) {
			continue
		}
		once, err1 := etkin(c.Policyler, n)
		sonra, err2 := etkin(t.Policyler, n)
		if err1 != nil || err2 != nil || once != sonra {
			f.dur(fmt.Sprintf("var olan %s üzerinde geçerli policy değişir", bol(n.Ad)), "")
		}
	}
}

func (f *fark) izinFarki(t tanim, c canli, yonetim []string) {
	kullanicilar := map[string]canliKullanici{}
	for _, k := range c.Kullanicilar {
		kullanicilar[k.Ad] = k
	}
	izinler, konular := map[string]izin{}, map[string]konuIzni{}
	konuAdi := func(k konuIzni) string { return k.Kullanici + " " + k.Vhost + " " + k.Exchange }
	for _, i := range c.Izinler {
		izinler[i.Kullanici+" "+i.Vhost] = i
	}
	for _, k := range c.KonuIzinleri {
		konular[konuAdi(k)] = k
	}
	taninan := map[string]bool{}
	nesneler := t.Topoloji.nesneler()
	uyan := func(eski, yeni string) string {
		re, ry := regexp.MustCompile(eski), regexp.MustCompile(yeni)
		var l []string
		for _, n := range nesneler {
			if ry.MatchString(n.Ad) && !re.MatchString(n.Ad) && !slices.Contains(l, n.Ad) {
				l = append(l, n.Ad)
			}
		}
		return bolHepsi(l)
	}
	for _, s := range t.Servisler {
		var bekleyen []string
		for n, giris := range s.girisler() {
			ad := fmt.Sprintf("%s (%c)", s.Ad, 'a'+n)
			taninan[giris] = true
			k, var_ := kullanicilar[giris]
			if !var_ {
				bekleyen = append(bekleyen, ad)
				continue
			}
			if len(k.Etiketler) > 0 {
				f.dur(ad+": servis girişinin yönetim etiketi var", "")
			}
			var i izin
			for _, x := range s.Izinler {
				if x.Kullanici == giris {
					i = x
				}
			}
			e, izinli := izinler[giris+" "+t.Vhost]
			delete(izinler, giris+" "+t.Vhost)
			e.Ac, e.Yaz, e.Oku = uygunDesen(e.Ac), uygunDesen(e.Yaz), uygunDesen(e.Oku)
			switch {
			case !izinli:
				f.Izinler = append(f.Izinler, i)
				f.satir("izin eklenir: %s; yazar: %s; okur: %s", ad, uyan(hicbiri, i.Yaz), uyan(hicbiri, i.Oku))
			case e.Ac != i.Ac:
				f.dur(ad+": broker'da nesne açma izni tanımdakinden farklı", "")
			case e != i:
				if f.desenGenisler(ad+" yazma izni", e.Yaz, i.Yaz) && f.desenGenisler(ad+" okuma izni", e.Oku, i.Oku) {
					f.Izinler = append(f.Izinler, i)
					f.Genisleyenler.Izinler = append(f.Genisleyenler.Izinler, e)
					f.satir("izin genişler: %s; yeni yazdığı: %s; yeni okuduğu: %s", ad, uyan(e.Yaz, i.Yaz), uyan(e.Oku, i.Oku))
				}
			}
			for _, x := range s.Konular {
				if x.Kullanici != giris {
					continue
				}
				y, var_ := konular[konuAdi(x)]
				delete(konular, konuAdi(x))
				neye := ad + " " + bol(x.Exchange)
				if !var_ {
					// Konu izni olmayan kullanıcı, erişebildiği exchange'de her anahtarı kullanır: izin eklemek onu daraltır.
					if izinli && (regexpUyar(e.Yaz, x.Exchange) || regexpUyar(e.Oku, x.Exchange)) {
						f.dur(neye+": bu exchange'e konu izni olmadan erişiyor; eklemek erişimi daraltır", "")
						continue
					}
					f.Konular = append(f.Konular, x)
					f.satir("konu izni eklenir: %s", neye)
					continue
				}
				y.Yaz, y.Oku = uygunDesen(y.Yaz), uygunDesen(y.Oku)
				if y != x && f.desenGenisler(neye+" yazma konusu", y.Yaz, x.Yaz) && f.desenGenisler(neye+" okuma konusu", y.Oku, x.Oku) {
					f.Konular = append(f.Konular, x)
					f.Genisleyenler.Konular = append(f.Genisleyenler.Konular, y)
					f.satir("konu izni genişler: %s", neye)
				}
			}
		}
		if len(bekleyen) > 0 {
			f.bekleyen = append(f.bekleyen, "broker'da henüz açılmamış girişin izinleri bekliyor: "+strings.Join(bekleyen, ", "))
		}
	}
	var yabanci, fazlaIzin []string
	for ad := range kullanicilar {
		if !taninan[ad] && !slices.Contains(yonetim, ad) {
			yabanci = append(yabanci, ad)
		}
	}
	for ad, i := range izinler {
		if taninan[i.Kullanici] {
			fazlaIzin = append(fazlaIzin, ad)
		}
	}
	for ad, k := range konular {
		if taninan[k.Kullanici] {
			fazlaIzin = append(fazlaIzin, ad)
		}
	}
	f.fazla("kullanıcı", yabanci)
	f.fazla("izin", fazlaIzin)
}

func (f *fark) desenGenisler(ne, eski, yeni string) bool {
	if g, err := genisler(eski, yeni); err != nil || !g {
		f.dur(ne+" daralıyor; izin yalnız genişler", "")
		return false
	}
	return true
}

func regexpUyar(desen, ad string) bool {
	re, err := regexp.Compile(desen)
	return err != nil || re.MatchString(ad)
}

// hata durma nedenlerinin ayrıntılı halidir (yalnız sunucu günlüğüne); neden yoksa nil.
func (f *fark) hata() error {
	var l []error
	for _, n := range f.nedenler {
		l = append(l, errors.New(strings.TrimSpace(n.Acik+" "+n.Ayrinti)))
	}
	if l == nil {
		return nil
	}
	return fmt.Errorf("motorun yapmayacağı bir fark var: %w", errors.Join(l...))
}

// ham planın sunucuda kalan ve onayın bağlandığı halidir: aynı fark hep aynı baytlar.
func (f *fark) ham(ortam string) ([]byte, error) {
	return json.MarshalIndent(struct {
		Ortam string `json:"ortam"`
		*fark
		Nedenler []neden `json:"nedenler,omitempty"`
	}{ortam, f, f.nedenler}, "", "  ")
}
