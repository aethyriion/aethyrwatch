output "servers" {
  value = { for name, s in module.server : name => { host = s.host, ipv4 = s.ipv4, instance_id = s.instance_id } }
}

output "root_passwords" {
  description = "For Vultr's web console only: the machines run no SSH."
  value       = { for name, s in module.server : name => s.root_password }
  sensitive   = true
}
