# Re-imports a 5.x netbox_interface, removed with `terraform state rm`, as the
# netbox_virtual_machine_interface it now is.
resource "netbox_virtual_machine_interface" "eth0" {
  virtual_machine_id = 7
  name               = "eth0"
}

import {
  to = netbox_virtual_machine_interface.eth0
  id = "42"
}
