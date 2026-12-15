# Dokploy ayarlarının kök modülü. Bugün boş: hiçbir Dokploy kaynağı yönetilmiyor. Sağlayıcının bizim alanlarımızı
# karşılayıp karşılamadığı ayrıca ölçülüyor; sonuca göre bu kök ya dolar ya da Dokploy için başka bir motor seçilir.
#
# Kurallar (agent/motor/tofu/denetim CI'da ve sunucuda denetler):
# - backend boş "local": state'in yolunu ajan verir (sunucuda yalnız root'un okuyabildiği dizin).
# - encryption yalnız "zorunlu" der: anahtar sağlayıcısını (OpenBao transit) ve yöntemi ajan verir. Ajan vermezse
#   OpenTofu state ve plan dosyasını şifresiz yazmayı reddeder.
# - Sağlayıcının adresi ve anahtarı gizli ve geçici değişkenlerdir: plan ve state dosyasına girmez, değeri ajan verir.

terraform {
  required_version = "= 1.13.11"

  required_providers {
    dokploy = {
      source  = "skylab-kulubu/dokploy"
      version = "= 0.8.1-skylab.1"
    }
  }

  backend "local" {}

  encryption {
    state {
      enforced = true
    }
    plan {
      enforced = true
    }
  }
}

variable "dokploy_adresi" {
  description = "Dokploy API adresi (…/api). Ajan verir; sunucunun iç adresi olduğu için depoya yazılmaz."
  type        = string
  sensitive   = true
  ephemeral   = true
}

variable "dokploy_anahtari" {
  description = "Dokploy API anahtarı. Ajan verir; OpenTofu gerçek anahtarı görmez, ajanın yerel vekiline giden koşuya özgü anahtarı görür."
  type        = string
  sensitive   = true
  ephemeral   = true
}

provider "dokploy" {
  host    = var.dokploy_adresi
  api_key = var.dokploy_anahtari
}
