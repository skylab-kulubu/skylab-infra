# TFLint ayarı: yerleşik "terraform" kural takımı, önerilen kurallar. Eklenti indirilmez.
config {
  call_module_type = "local"
}

plugin "terraform" {
  enabled = true
  preset  = "recommended"
}
