# GitHub ayarları

`ayarlar.json` bu deponun GitHub'daki dal kurallarının ve ortamlarının istenen hâlidir. Hiçbir yer bu dosyayı GitHub'a
uygulamaz: ayar GitHub'da elle değişir, aynı değişiklik buraya PR ile yazılır. Yayın ajanının gece farkı ikisini
karşılaştırır ve ayrılırsa haber verir ([anlatımı](../agent/README.md#gece-farkı)).

- Yalnız burada yazılı alanlar karşılaştırılır; GitHub'ın eklediği yeni alan fark sayılmaz. Kural, ortam, zorunlu denetim ve
  izinli dal listeleri ise tam olmalıdır: fazlası da eksiği de farktır.
- Onaylayıcının yalnız türü ve sayısı yazılır. Kim olduğunu ajan kendi koduna gömülü onaylayıcı listesiyle karşılaştırır.
- Kuralı kimin atlayabildiği (`bypass_actors`) ve depo yöneticisi yetkisi isteyen öteki ayarlar okunmaz; ajanın o yetkisi yoktur.
