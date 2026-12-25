package domain

import (
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Headers a client sends on sign-in and token refresh to describe itself.
// They are headers rather than body fields so older servers, which reject
// unknown JSON fields, keep accepting newer clients.
const (
	HeaderInstallID   = "X-LiveTrans-Install-ID"
	HeaderPlatform    = "X-LiveTrans-Platform"
	HeaderDeviceModel = "X-LiveTrans-Device-Model"
	HeaderAppVersion  = "X-LiveTrans-App-Version"
	// HeaderVirtual names the virtual machine or simulator the client runs
	// in, when it can tell; absent on real hardware.
	HeaderVirtual = "X-LiveTrans-Virtual"
)

var devicePlatforms = map[string]bool{"ios": true, "ipados": true, "android": true, "windows": true, "macos": true, "linux": true, "chromeos": true, "web": true}

// deviceVirtuals are the virtual environments a client may report: Apple's
// Simulator, the Android Emulator, desktop hypervisors, or "other".
var deviceVirtuals = map[string]bool{"simulator": true, "emulator": true, "vmware": true, "virtualbox": true, "parallels": true, "hyperv": true, "qemu": true, "utm": true, "other": true}

// DeviceInfo is what a client reports about itself. Only InstallID is
// required; a platform, model or version that does not validate is dropped
// instead of failing the request.
type DeviceInfo struct {
	InstallID  string
	Platform   string
	Model      string
	AppVersion string
	Virtual    string
}

// ParseDeviceInfo validates the reported values. ok is false without a usable
// install id. An unknown virtual environment name becomes "other".
func ParseDeviceInfo(installID, platform, model, appVersion, virtual string) (DeviceInfo, bool) {
	installID = strings.TrimSpace(installID)
	if installID == "" || len(installID) > 128 || !printable(installID) {
		return DeviceInfo{}, false
	}
	info := DeviceInfo{InstallID: installID}
	if p := strings.ToLower(strings.TrimSpace(platform)); devicePlatforms[p] {
		info.Platform = p
	}
	if m := strings.TrimSpace(model); m != "" && utf8.RuneCountInString(m) <= 64 && printable(m) {
		info.Model = m
	}
	if v := strings.TrimSpace(appVersion); v != "" && utf8.RuneCountInString(v) <= 32 && printable(v) {
		info.AppVersion = v
	}
	if v := strings.ToLower(strings.TrimSpace(virtual)); v != "" {
		if !deviceVirtuals[v] {
			v = "other"
		}
		info.Virtual = v
	}
	return info, true
}

func printable(value string) bool {
	if !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// DeviceStore records devices and signs them out remotely.
type DeviceStore interface {
	// RecordDevice links the refresh token family to the device, refreshes
	// the device row (last seen, platform, model, version) and clears an
	// earlier remote sign-out, since the device has signed in again.
	RecordDevice(ctx context.Context, user, family uuid.UUID, device DeviceInfo, now time.Time) error
	// SignOutDevice revokes every refresh token the device holds and its
	// active translation sessions, and hides it from the device list until it
	// signs in again. It reports ErrNotFound for another user's device.
	SignOutDevice(ctx context.Context, user, device uuid.UUID, now time.Time) error
	// SignOutOtherDevices keeps only the refresh token family of keepHash
	// (linked to keepInstall) and signs out every other device of the user.
	// It reports ErrUnauthorized when keepHash is not the user's live token.
	SignOutOtherDevices(ctx context.Context, user uuid.UUID, keepHash []byte, keepInstall string, now time.Time) error
}
