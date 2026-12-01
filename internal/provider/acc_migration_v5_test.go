//go:build acctest

package provider_test

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/fbreckle/go-netbox/netbox/client/users"
	"github.com/fbreckle/go-netbox/netbox/models"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// testAccV1Token creates a v1 token of the admin user, the only token version provider v5 sends,
// and deletes it when the test ends.
func testAccV1Token(t *testing.T) string {
	t.Helper()
	client, err := testAccClient()
	if err != nil {
		t.Fatal(err)
	}
	userList, err := client.Users.UsersUsersList(users.NewUsersUsersListParams().WithUsername([]string{"admin"}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(userList.Payload.Results) == 0 {
		t.Skip("no admin user to own a v1 token")
	}
	version := int64(1)
	userID := userList.Payload.Results[0].ID
	created, err := client.Users.UsersTokensCreate(users.NewUsersTokensCreateParams().WithData(&models.WritableToken{
		User:         &userID,
		Version:      &version,
		WriteEnabled: true,
		Description:  "v5 migration acceptance test",
	}), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = client.Users.UsersTokensDestroy(users.NewUsersTokensDestroyParams().WithID(created.Payload.ID), nil)
	})
	return created.Payload.Token
}

// TestAccNetboxMigrationFromV5_device creates devices with provider v5.8.0 from the registry, then
// applies the same configuration with this provider: each device keeps its id (no replacement) and
// plans no change. The v5 state of a device without local_context_data does not decode against
// this provider's schema (the unset value is ""); one with it decodes but holds v5's other unset
// strings as "".
func TestAccNetboxMigrationFromV5_device(t *testing.T) {
	// The provider under test answers for the address the v5 state is recorded under.
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "e-breuninger")
	testAccPreCheck(t)
	v1Token := testAccV1Token(t)
	testName := testAccGetTestName("v5migr")
	// Shared by both providers: the same syntax in v5 and here.
	common := fmt.Sprintf(`
resource "netbox_site" "test" {
  name = "%[1]s"
}
resource "netbox_manufacturer" "test" {
  name = "%[1]s"
}
resource "netbox_device_type" "test" {
  manufacturer_id = netbox_manufacturer.test.id
  model           = "%[1]s"
}
resource "netbox_device_role" "test" {
  name      = "%[1]s"
  color_hex = "123456"
}
resource "netbox_device" "test" {
  name           = "%[1]s"
  device_type_id = netbox_device_type.test.id
  role_id        = netbox_device_role.test.id
  site_id        = netbox_site.test.id
}
resource "netbox_device" "context" {
  name               = "%[1]s-context"
  device_type_id     = netbox_device_type.test.id
  role_id            = netbox_device_role.test.id
  site_id            = netbox_site.test.id
  local_context_data = jsonencode({ a = 1 })
}
`, testName)
	v5Config := fmt.Sprintf(`
provider "netbox" {
  server_url = "%[1]s"
  api_token  = "%[2]s"
}
`, os.Getenv("NETBOX_SERVER_URL"), v1Token) + common
	devices := []string{"netbox_device.test", "netbox_device.context"}
	v5IDs := map[string]string{}
	resource.Test(t, resource.TestCase{
		Steps: []resource.TestStep{
			{
				ExternalProviders: map[string]resource.ExternalProvider{
					"netbox": {Source: "registry.terraform.io/e-breuninger/netbox", VersionConstraint: "5.8.0"},
				},
				Config: v5Config,
				Check: func(state *terraform.State) error {
					for _, name := range devices {
						v5IDs[name] = state.RootModule().Resources[name].Primary.ID
					}
					return nil
				},
			},
			{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Config:                   common,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction("netbox_device.test", plancheck.ResourceActionNoop),
						plancheck.ExpectResourceAction("netbox_device.context", plancheck.ResourceActionNoop),
					},
				},
				Check: func(state *terraform.State) error {
					for _, name := range devices {
						if id := state.RootModule().Resources[name].Primary.ID; id != v5IDs[name] {
							return fmt.Errorf("%s: id %q, want %q (replaced instead of migrated)", name, id, v5IDs[name])
						}
					}
					return nil
				},
			},
		},
	})
}

// TestAccNetboxMigrationFromV5_reshaped creates, with provider v5.8.0 from the registry, one object
// of each resource whose v5 state does not decode against this provider's schema: a permission and
// a custom field without constraints/default (stored by v5 as "", not valid JSON), and a custom
// field choice set and a VLAN group (extra_choices and vid_ranges were lists of pairs). It adds a
// cable, whose a_termination and b_termination blocks are dropped as unknown attributes. Applying
// the 6.0 rewrite of the configuration keeps every id and plans no change for the four: the id-only
// state upgrade and the refresh replace the former `terraform state rm` and re-import.
func TestAccNetboxMigrationFromV5_reshaped(t *testing.T) {
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "e-breuninger")
	testAccPreCheck(t)
	v1Token := testAccV1Token(t)
	testName := testAccGetTestName("v5reshape")
	// Custom field names allow only lowercase letters, digits and underscores.
	cfName := strings.ToLower(strings.ReplaceAll(testName, "-", "_"))
	// Shared by both providers: the same syntax in v5 and here.
	common := fmt.Sprintf(`
resource "netbox_site" "test" {
  name = "%[1]s"
}
resource "netbox_manufacturer" "test" {
  name = "%[1]s"
}
resource "netbox_device_type" "test" {
  manufacturer_id = netbox_manufacturer.test.id
  model           = "%[1]s"
}
resource "netbox_device_role" "test" {
  name      = "%[1]s"
  color_hex = "123456"
}
resource "netbox_device" "a" {
  name           = "%[1]s-a"
  device_type_id = netbox_device_type.test.id
  role_id        = netbox_device_role.test.id
  site_id        = netbox_site.test.id
}
resource "netbox_device" "b" {
  name           = "%[1]s-b"
  device_type_id = netbox_device_type.test.id
  role_id        = netbox_device_role.test.id
  site_id        = netbox_site.test.id
}
resource "netbox_device_interface" "a" {
  device_id = netbox_device.a.id
  name      = "eth0"
  type      = "1000base-t"
}
resource "netbox_device_interface" "b" {
  device_id = netbox_device.b.id
  name      = "eth0"
  type      = "1000base-t"
}
`, testName)
	v5Config := fmt.Sprintf(`
provider "netbox" {
  server_url = "%[1]s"
  api_token  = "%[2]s"
}
`, os.Getenv("NETBOX_SERVER_URL"), v1Token) + common + fmt.Sprintf(`
resource "netbox_permission" "test" {
  name         = "%[1]s"
  enabled      = true
  object_types = ["dcim.site"]
  actions      = ["view"]
}
resource "netbox_custom_field" "test" {
  name          = "%[2]s"
  type          = "text"
  content_types = ["dcim.site"]
}
resource "netbox_custom_field_choice_set" "test" {
  name          = "%[1]s"
  extra_choices = [["a", "A"], ["b", "B"]]
}
resource "netbox_vlan_group" "test" {
  name       = "%[1]s"
  slug       = "%[1]s"
  vid_ranges = [[100, 199], [300, 399]]
}
resource "netbox_cable" "test" {
  a_termination {
    object_type = "dcim.interface"
    object_id   = netbox_device_interface.a.id
  }
  b_termination {
    object_type = "dcim.interface"
    object_id   = netbox_device_interface.b.id
  }
  status = "connected"
}
`, testName, cfName)
	v6Config := common + fmt.Sprintf(`
resource "netbox_permission" "test" {
  name         = "%[1]s"
  enabled      = true
  object_types = ["dcim.site"]
  actions      = ["view"]
}
resource "netbox_custom_field" "test" {
  name         = "%[2]s"
  type         = "text"
  object_types = ["dcim.site"]
}
resource "netbox_custom_field_choice_set" "test" {
  name          = "%[1]s"
  extra_choices = [{ value = "a", label = "A" }, { value = "b", label = "B" }]
}
resource "netbox_vlan_group" "test" {
  name       = "%[1]s"
  slug       = "%[1]s"
  vid_ranges = [{ start = 100, end = 199 }, { start = 300, end = 399 }]
}
resource "netbox_cable" "test" {
  a_side = { device_interface_ids = [netbox_device_interface.a.id] }
  b_side = { device_interface_ids = [netbox_device_interface.b.id] }
  status = "connected"
}
`, testName, cfName)
	upgraded := []string{
		"netbox_permission.test",
		"netbox_custom_field.test",
		"netbox_custom_field_choice_set.test",
		"netbox_vlan_group.test",
	}
	migrated := append(upgraded, "netbox_cable.test")
	checks := make([]plancheck.PlanCheck, 0, len(migrated))
	for _, name := range upgraded {
		checks = append(checks, plancheck.ExpectResourceAction(name, plancheck.ResourceActionNoop))
	}
	// The cable's state decodes as is, so it plans the in-place clearing of the "" v5 stored for
	// its unset strings, as every object created by v5 does.
	checks = append(checks, plancheck.ExpectResourceAction("netbox_cable.test", plancheck.ResourceActionUpdate))
	v5IDs := map[string]string{}
	resource.Test(t, resource.TestCase{
		Steps: []resource.TestStep{
			{
				ExternalProviders: map[string]resource.ExternalProvider{
					"netbox": {Source: "registry.terraform.io/e-breuninger/netbox", VersionConstraint: "5.8.0"},
				},
				Config: v5Config,
				Check: func(state *terraform.State) error {
					for _, name := range migrated {
						v5IDs[name] = state.RootModule().Resources[name].Primary.ID
					}
					return nil
				},
			},
			{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Config:                   v6Config,
				ConfigPlanChecks:         resource.ConfigPlanChecks{PreApply: checks},
				Check: func(state *terraform.State) error {
					for _, name := range migrated {
						if id := state.RootModule().Resources[name].Primary.ID; id != v5IDs[name] {
							return fmt.Errorf("%s: id %q, want %q (replaced instead of migrated)", name, id, v5IDs[name])
						}
					}
					return nil
				},
			},
		},
	})
}
