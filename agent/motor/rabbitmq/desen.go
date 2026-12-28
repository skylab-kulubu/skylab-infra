package rabbitmq

import (
	"errors"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
)

// enCokDurum kapsar'ın gezdiği durumların sınırıdır; servis adı listeleri birkaç yüzü geçmez.
const enCokDurum = 20000

// genisler eski desenin eşlediği her adı yeni desenin de eşlediğini söyler: policy ve izin desenleri yalnız bu yönde
// değişebilir. Bugünkü nesnelere bakmakla yetinmez, desenlerin kendisini karşılaştırır: ikisinin durum makinesini yan yana
// yürütür ve eskinin kabul edip yeninin etmediği bir ad arar. Ad boş değildir ("^$" bu yüzden "hiçbiri" demektir) ve
// ASCII'dir (tanımlar başka karakter taşıyamaz). Karşılaştıramadığı desende hata döner; çağıran bunu "genişlemiyor" sayar.
func genisler(eski, yeni string) (bool, error) {
	a, err := yeniMakine(eski)
	if err != nil {
		return false, err
	}
	b, err := yeniMakine(yeni)
	if err != nil {
		return false, err
	}
	type cift struct {
		a, b durum
		bas  bool
	}
	kuyrukta := []cift{{bas: true}}
	gorulen := map[string]bool{}
	for len(kuyrukta) > 0 {
		c := kuyrukta[0]
		kuyrukta = kuyrukta[1:]
		if !c.bas && a.kabul(c.a) && !b.kabul(c.b) {
			return false, nil
		}
		if c.b.esledi {
			continue // yeni desen bu başlangıçla devam eden her adı eşler
		}
		ka, kb := a.kapanis(c.a, c.bas, false), b.kapanis(c.b, c.bas, false)
		for r := rune(' '); r <= '~'; r++ {
			s := cift{a: a.ilerle(c.a, ka, r), b: b.ilerle(c.b, kb, r)}
			k := s.a.anahtar() + "|" + s.b.anahtar()
			if gorulen[k] {
				continue
			}
			if len(gorulen) == enCokDurum {
				return false, errors.New("desenler karşılaştırılamayacak kadar karmaşık")
			}
			gorulen[k] = true
			kuyrukta = append(kuyrukta, s)
		}
	}
	return true, nil
}

// makine derlenmiş bir desendir. Desen adın herhangi bir yerinde eşleşebilir (RabbitMQ'da da öyle).
type makine struct{ p *syntax.Prog }

// durum bir makinenin okuduğu ön ekten sonraki halidir: etkin komutlar ve desenin çoktan eşleşip eşleşmediği.
type durum struct {
	komutlar []uint32
	esledi   bool
}

func (d durum) anahtar() string {
	if d.esledi {
		return "+"
	}
	var b strings.Builder
	for _, k := range d.komutlar {
		b.WriteString(strconv.FormatUint(uint64(k), 36) + ",")
	}
	return b.String()
}

// desenOku deseni broker'ın okuduğu gibi okur. Broker PCRE kullanır, bu paket Go'nun desenini: sayılı yineleme ("{") ve
// "(?" ile başlayan gruplar ikisinde farklı anlaşılabildiği için hiç kabul edilmez.
func desenOku(desen string) (*syntax.Regexp, error) {
	if strings.Contains(desen, "{") || strings.Contains(desen, "(?") {
		return nil, errors.New("desende { ya da (? kullanılamaz")
	}
	re, err := syntax.Parse(desen, syntax.Perl)
	if err != nil {
		return nil, errors.New("desen okunamadı")
	}
	return re, nil
}

func yeniMakine(desen string) (*makine, error) {
	re, err := desenOku(desen)
	if err != nil {
		return nil, err
	}
	p, err := syntax.Compile(re.Simplify())
	if err != nil {
		return nil, errors.New("desen okunamadı")
	}
	for _, i := range p.Inst {
		// Yalnız adın başı ve sonu: sözcük sınırı ya da satır başı izin ve policy desenlerinde kullanılmaz.
		if i.Op == syntax.InstEmptyWidth && syntax.EmptyOp(i.Arg)&^(syntax.EmptyBeginText|syntax.EmptyEndText) != 0 {
			return nil, errors.New("desende desteklenmeyen bir sınır var")
		}
	}
	return &makine{p}, nil
}

// kapanis durumdan karakter okumadan varılan komutlardır. Desen her yerde başlayabildiği için başlangıç hep etkindir.
func (m *makine) kapanis(d durum, bas, son bool) []uint32 {
	var izinli syntax.EmptyOp
	if bas {
		izinli |= syntax.EmptyBeginText
	}
	if son {
		izinli |= syntax.EmptyEndText
	}
	gorulen := make([]bool, len(m.p.Inst))
	yigin := append([]uint32{uint32(m.p.Start)}, d.komutlar...)
	var l []uint32
	for len(yigin) > 0 {
		k := yigin[len(yigin)-1]
		yigin = yigin[:len(yigin)-1]
		if gorulen[k] {
			continue
		}
		gorulen[k] = true
		switch i := &m.p.Inst[k]; i.Op {
		case syntax.InstAlt, syntax.InstAltMatch:
			yigin = append(yigin, i.Out, i.Arg)
		case syntax.InstCapture, syntax.InstNop:
			yigin = append(yigin, i.Out)
		case syntax.InstEmptyWidth:
			if syntax.EmptyOp(i.Arg)&^izinli == 0 {
				yigin = append(yigin, i.Out)
			}
		case syntax.InstFail:
		default:
			l = append(l, k)
		}
	}
	return l
}

func (m *makine) esler(l []uint32) bool {
	return slices.ContainsFunc(l, func(k uint32) bool { return m.p.Inst[k].Op == syntax.InstMatch })
}

// kabul ad burada bitse desenin eşleşeceğini söyler.
func (m *makine) kabul(d durum) bool { return d.esledi || m.esler(m.kapanis(d, false, true)) }

// ilerle bir karakter okur. kapanis d'nin (adın sonu olmayan) kapanışıdır.
func (m *makine) ilerle(d durum, kapanis []uint32, r rune) durum {
	if d.esledi || m.esler(kapanis) {
		return durum{esledi: true}
	}
	var s durum
	for _, k := range kapanis {
		if i := &m.p.Inst[k]; i.MatchRune(r) {
			s.komutlar = append(s.komutlar, i.Out)
		}
	}
	slices.Sort(s.komutlar)
	s.komutlar = slices.Compact(s.komutlar)
	return s
}
