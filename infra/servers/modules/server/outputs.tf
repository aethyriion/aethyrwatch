output "host" { value = cloudflare_dns_record.server.name }
output "ipv4" { value = vultr_instance.server.main_ip }
output "instance_id" { value = vultr_instance.server.id }
output "root_password" {
  value     = vultr_instance.server.default_password
  sensitive = true
}
output "ports" { value = local.ports }
