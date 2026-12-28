# shellcheck shell=bash
# Rol ayrımının SQL akışları. Kaynak alınır (source); kendisi hiçbir yere bağlanmaz, yalnız stdout'a SQL yazar:
#   db_rol_akis ayir    uygulama schema_migrations | psql …   (süper kullanıcı, ürün veritabanı)
#   db_rol_akis denetim uygulama schema_migrations | psql …   (salt okur)
#   db_rol_akis geri    uygulama schema_migrations | psql …   (süper kullanıcı)
# psql -X -v ON_ERROR_STOP=1 ile koşulur. İş ancak çıkış 0 VE çıktının son satırı "DB_ROL_TAMAM <kip>" ise tamamdır.
# İkisinden biri yoksa sonuç BİLİNMİYOR sayılır: bağlantı COMMIT ile işaret arasında kopmuş olabilir. Çağıran, durumu
# "denetim" kipiyle okur; denetim geçerse ayrım yerindedir.
# Boş ya da yarım kopyalanmış SQL dosyası "tamam" diyemez: her dosya son satırında bir işaret koyar, akış onu arar.
DB_ROL_DIZIN=${DB_ROL_DIZIN:-$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)}

# Ad yalnız küçük ASCII harf, rakam ve alt çizgi. Karakterler tek tek yazılı: tr_TR yerelinde [a-z] i harfini kaçırır.
db_rol_ad() {
  case $1 in
    '' | _* | [0123456789]* | *[!abcdefghijklmnopqrstuvwxyz0123456789_]* | *_owner | *_a | *_b) return 1 ;;
  esac
  ((${#1} <= 40))
}

# db_rol_tam_mi AD…: adı verilen dosyalar sonuna kadar okunmadıysa hata veren SQL.
db_rol_tam_mi() {
  local ad
  for ad; do
    printf "DO \$tam\$ BEGIN IF current_setting('dbrol.%s_tam', true) IS DISTINCT FROM 'evet' THEN RAISE EXCEPTION 'DUR_EKSIK_DOSYA: %s.sql'; END IF; END \$tam\$;\n" "$ad" "$ad"
  done
}

db_rol_akis() {
  local kip=$1 r=$2 gt=$3
  if ! { db_rol_ad "$r" && db_rol_ad "$gt"; }; then echo "DUR_AD: rol ya da tablo adı geçersiz" >&2; return 2; fi
  printf "\\\\set ON_ERROR_STOP on\n\\\\set r '%s'\n\\\\set gt '%s'\n" "$r" "$gt"
  printf "SET dbrol.%s_tam = '';\n" ayir geri denetim
  case $kip in
    ayir) cat "$DB_ROL_DIZIN/ayir.sql" "$DB_ROL_DIZIN/denetim.sql" && db_rol_tam_mi ayir denetim &&
      printf 'COMMIT;\n\\echo DB_ROL_TAMAM ayir\n' ;;
    geri) cat "$DB_ROL_DIZIN/geri.sql" && db_rol_tam_mi geri && printf 'COMMIT;\n\\echo DB_ROL_TAMAM geri\n' ;;
    denetim)
      printf '%s\n' 'BEGIN TRANSACTION READ ONLY;' "SET LOCAL statement_timeout = '10s';" \
        'SET LOCAL search_path = pg_catalog;' "SET LOCAL dbrol.r = :'r';" "SET LOCAL dbrol.gt = :'gt';"
      cat "$DB_ROL_DIZIN/denetim.sql" && db_rol_tam_mi denetim && printf 'ROLLBACK;\n\\echo DB_ROL_TAMAM denetim\n' ;;
    *) echo "DUR_KIP: ayir | denetim | geri" >&2; return 2 ;;
  esac
}
