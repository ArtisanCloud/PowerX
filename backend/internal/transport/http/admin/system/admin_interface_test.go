package system

import "testing"

func TestSetupAdminInterfaceInventory(t *testing.T) {
	t.Setenv("POWERX_ADMIN_PROFILE_ID", "")
	if !validAdminInterface("") || !validAdminInterface("standard") || validAdminInterface("craft") {
		t.Fatal("standard installations must accept their existing format and reject unavailable profiles")
	}
	t.Setenv("POWERX_ADMIN_PROFILE_ID", "craft")
	if !validAdminInterface("craft") || validAdminInterface("other") {
		t.Fatal("custom installations must validate the exact published profile")
	}
}
