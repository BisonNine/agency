/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

// Package devicegw implements the `agency devices` CLI: provision + print a pairing
// QR for external OpenClaw-protocol devices (e.g. the Rabbit R1) and approve or
// reject pending device pairings. A running gateway picks up the config/token
// change automatically within a few seconds.
package devicegw

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"go.bison9.com/agency/app"
	"go.bison9.com/agency/channels/device"
	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/internal"
	"go.bison9.com/agency/internal/perms"
	"go.bison9.com/agency/utils"
)

// NewDevicesCommand returns the `agency devices` command group.
func NewDevicesCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "devices",
		Short: "Pair and manage external devices (e.g. Rabbit R1)",
		Long: "Provision and print a pairing QR for external OpenClaw-protocol devices, and\n" +
			"approve or reject pending device pairings. The QR carries the connection URL and a\n" +
			"shared token; scan it with the device. First connection creates a pending pairing\n" +
			"you approve here or in the WebUI.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newPairCommand(), newListCommand(), newApproveCommand(), newRejectCommand(), newRemoveCommand())
	return cmd
}

func openStore() (*device.Store, *config.Config, error) {
	cfg, err := config.LoadConfig(internal.GetConfigPath())
	if err != nil {
		return nil, nil, err
	}
	// The pairing database is a secret store: it keeps the configured mode.
	perms.SetPolicy(perms.PolicyFor(cfg))
	stateDir := filepath.Join(cfg.DataDir(), global.InternalDir)
	if mkErr := os.MkdirAll(stateDir, perms.SecretModes().Dir); mkErr != nil {
		return nil, nil, mkErr
	}
	store, err := device.OpenStore(context.Background(), filepath.Join(stateDir, "gateway.db"))
	if err != nil {
		return nil, nil, err
	}
	return store, cfg, nil
}

// lanIPv4s lists the LAN addresses the QR advertises; replaced in tests.
var lanIPv4s = device.LANIPv4s

func newPairCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "pair",
		Short: "Provision the device listener and print a pairing QR code",
		Args:  cobra.NoArgs,
		RunE:  func(_ *cobra.Command, _ []string) error { return pair() },
	}
}

func pair() error {
	configPath := internal.GetConfigPath()
	cfg, changed, err := device.EnsureProvisioned(configPath)
	if err != nil {
		return fmt.Errorf("provision device listener: %w", err)
	}
	dev := cfg.Channels.Device
	devicePort := dev.Port
	if devicePort == 0 {
		devicePort = device.DefaultDevicePort
	}
	payload, err := device.BuildSetupPayload(dev.ExternalURL, cfg.Gateway.ExternalURL, lanIPv4s(), devicePort, dev.Token, dev.TLS)
	if err != nil {
		return fmt.Errorf("build setup payload: %w", err)
	}
	encoded, err := payload.Encode()
	if err != nil {
		return fmt.Errorf("encode setup payload: %w", err)
	}
	ascii, err := device.RenderQRCodeASCII(encoded)
	if err != nil {
		return fmt.Errorf("render qr: %w", err)
	}

	fmt.Println("Scan this QR code with your device:")
	fmt.Println()
	fmt.Println(ascii)
	fmt.Println("Setup payload:", encoded)
	fmt.Println("Connect URLs:")
	for _, host := range payload.IPs {
		fmt.Printf("  %s://%s:%d\n", payload.Protocol, host, payload.Port)
	}
	if changed {
		fmt.Printf("(generated a shared token and enabled the device listener; a running %s will pick this up within a few seconds)\n", app.ShortName())
	}
	host := dev.Host
	if host == "" {
		host = "127.0.0.1"
	}
	if device.IsLoopbackHost(host) {
		fmt.Printf("WARNING: the device listener is on loopback (%s); enable local-network listening in the WebUI (or set channels.device.host=0.0.0.0) so devices can connect.\n", host)
	}
	if dev.ExternalURL == "" && len(payload.IPs) == 0 {
		fmt.Println("WARNING: no routable LAN IPv4 address detected; set channels.device.external_url.")
	}
	fmt.Printf("\nAfter the device connects, approve it with: %s devices approve <request-id>\n", app.BinaryName())
	return nil
}

func newListCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List pending and paired devices",
		Args:  cobra.NoArgs,
		RunE:  func(_ *cobra.Command, _ []string) error { return list() },
	}
}

func list() error {
	store, _, err := openStore()
	if err != nil {
		return err
	}
	defer utils.CloseQuietly(store)
	ctx := context.Background()

	pending, err := store.ListPending(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("Pending (%d):\n", len(pending))
	for _, p := range pending {
		name := p.DisplayName
		if name == "" {
			name = p.ClientID
		}
		fmt.Printf("  %s  %s  device=%s  role=%s\n", p.RequestID, name, p.DeviceID, p.Role)
	}

	paired, err := store.ListPaired(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("Paired (%d):\n", len(paired))
	for _, d := range paired {
		name := d.DisplayName
		if name == "" {
			name = d.ClientID
		}
		fmt.Printf("  %s  %s  roles=%v\n", d.DeviceID, name, d.Roles)
	}
	return nil
}

func newApproveCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "approve <request-id>",
		Short: "Approve a pending device pairing",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return approve(args[0]) },
	}
}

func approve(requestID string) error {
	store, _, err := openStore()
	if err != nil {
		return err
	}
	defer utils.CloseQuietly(store)
	dev, _, err := store.Approve(context.Background(), requestID, nil, nil)
	if err != nil {
		return err
	}
	fmt.Printf("Approved device %s\n", dev.DeviceID)
	return nil
}

func newRejectCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "reject <request-id>",
		Short: "Reject a pending device pairing",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return reject(args[0]) },
	}
}

func reject(requestID string) error {
	store, _, err := openStore()
	if err != nil {
		return err
	}
	defer utils.CloseQuietly(store)
	if err := store.Reject(context.Background(), requestID); err != nil {
		return err
	}
	fmt.Printf("Rejected pairing request %s\n", requestID)
	return nil
}

func newRemoveCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <device-id>",
		Short: "Remove a paired device and revoke its tokens",
		Args:  cobra.ExactArgs(1),
		RunE:  func(_ *cobra.Command, args []string) error { return remove(args[0]) },
	}
}

func remove(deviceID string) error {
	store, _, err := openStore()
	if err != nil {
		return err
	}
	defer utils.CloseQuietly(store)
	if err := store.RemovePaired(context.Background(), deviceID); err != nil {
		return err
	}
	fmt.Printf("Removed device %s (tokens revoked)\n", deviceID)
	return nil
}
