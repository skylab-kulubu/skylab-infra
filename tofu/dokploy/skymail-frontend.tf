# İlk yönetilen kaynak: sandbox'taki skymail-frontend uygulaması. Bugün yalnız içe aktarılır, yani state'e yazılır.
# Dokploy'a yazma isteği gitmez: kökün yazma uçları kapalıdır (agent/motor/tofu/sabitler, DokployYazma) ve ajan içe
# aktarmadan başka bir şey içeren planı uygulamaz.
#
# Kimlikler depoda durmaz: değerleri sunucudaki yerel değişken dosyasındadır. Dosya yokken plan "değer yok" diye düşer,
# hiçbir şey uygulanmaz.
#
# Burada yalnız zorunlu alanlar ve kaynağın türü yazılı. Planda içe aktarmanın yanında bir "güncelle" görünürse
# Dokploy'da dolu, burada boş bir alan vardır: içe aktarmadan önce buraya eklenir. Aynı satırda application_status ve
# network_ids gibi sağlayıcının hesapladığı alanlar da görünür, onlar eklenmez.

variable "sandbox_ortam_kimligi" {
  description = "Sandbox projesinin varsayılan ortamının Dokploy kimliği."
  type        = string
  sensitive   = true

  validation {
    condition     = can(regex("^[A-Za-z0-9_-]{1,64}$", var.sandbox_ortam_kimligi))
    error_message = "Kimlik yalnız harf, rakam, - ve _ taşır."
  }
}

variable "sandbox_skymail_frontend_kimligi" {
  description = "Sandbox skymail-frontend uygulamasının Dokploy kimliği."
  type        = string
  sensitive   = true

  validation {
    condition     = can(regex("^[A-Za-z0-9_-]{1,64}$", var.sandbox_skymail_frontend_kimligi))
    error_message = "Kimlik yalnız harf, rakam, - ve _ taşır."
  }
}

# nonsensitive: gizli işaretli bir değer kaynağa geçerse OpenTofu içe aktarmayı "güncelle" diye planlar. Kimlik plan
# özetine yine girmez (özet yalnız alan adlarını yazar), state ve plan dosyası şifrelidir.
import {
  to = dokploy_application.sandbox_skymail_frontend
  id = nonsensitive(var.sandbox_skymail_frontend_kimligi)
}

resource "dokploy_application" "sandbox_skymail_frontend" {
  name           = "skymail-frontend"
  environment_id = nonsensitive(var.sandbox_ortam_kimligi)
  source_type    = "docker"
  docker_image   = "ghcr.io/skylab-kulubu/skymail-frontend:sandbox"

  lifecycle {
    # İmajı yayın değiştirir.
    ignore_changes = [docker_image]
  }
}
