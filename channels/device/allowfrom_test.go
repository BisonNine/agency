/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package device

import (
	"context"
	"testing"

	"go.bison9.com/agency/bus"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/identity"
)

func deviceSender(id string) bus.SenderInfo {
	return bus.SenderInfo{
		Platform:    "device",
		PlatformID:  id,
		CanonicalID: identity.BuildCanonicalID("device", id),
	}
}

// TestDeviceChannelEmptyAllowFromAllowsPairedDevice guards the fix: with no
// allow_from configured, a paired device must NOT be dropped by the sender
// allow-list (the gateway already authenticates via token + pairing). An empty
// allow-list previously meant "deny all", silently dropping every device turn.
func TestDeviceChannelEmptyAllowFromAllowsPairedDevice(t *testing.T) {
	dc, err := NewDeviceChannel(config.DeviceChannelConfig{Enabled: true}, t.TempDir(), false, bus.NewMessageBus(), "", nil)
	if err != nil {
		t.Fatalf("NewDeviceChannel: %v", err)
	}
	defer func() {
		if stopErr := dc.Stop(context.Background()); stopErr != nil {
			t.Errorf("Stop: %v", stopErr)
		}
	}()

	if !dc.IsAllowedSender(deviceSender("dev1")) {
		t.Fatal("empty allow_from should allow a paired device, but the sender was rejected")
	}
}

// TestDeviceChannelExplicitAllowFromRestricts confirms an explicit allow_from
// still restricts: a device not on the list is rejected.
func TestDeviceChannelExplicitAllowFromRestricts(t *testing.T) {
	dc, err := NewDeviceChannel(
		config.DeviceChannelConfig{Enabled: true, AllowFrom: config.FlexibleStringSlice{"device:allowed"}},
		t.TempDir(), false, bus.NewMessageBus(), "", nil,
	)
	if err != nil {
		t.Fatalf("NewDeviceChannel: %v", err)
	}
	defer func() {
		if stopErr := dc.Stop(context.Background()); stopErr != nil {
			t.Errorf("Stop: %v", stopErr)
		}
	}()

	if dc.IsAllowedSender(deviceSender("someone-else")) {
		t.Fatal("a device not in an explicit allow_from must be rejected")
	}
}
