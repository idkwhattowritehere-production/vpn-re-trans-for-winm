// Package hwid implements the INCY HWID algorithm documented at
// https://docs.incy.cc/hwid/ — without copying any other device's identity.
//
//	hwid = hashToUuid(SHA256("incy_hwid_" + deviceId))
//
// For the gateway we generate our own random deviceId on first run and keep it
// in config.json (0600). Android builds can instead derive deviceId from
// ANDROID_ID + Build.* via DeriveAndroid.
package hwid

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// RandomDeviceID returns 32 random hex chars, used as the raw device id.
func RandomDeviceID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// FromDeviceID computes the INCY-formatted HWID (uppercase UUID 8-4-4-4-12)
// from a raw device id per the documented algorithm.
func FromDeviceID(deviceID string) string {
	sum := sha256.Sum256([]byte("incy_hwid_" + deviceID))
	return hashToUUID(hex.EncodeToString(sum[:]))
}

// DeriveAndroid builds the raw Android deviceId exactly like INCY does:
// "androidId|manufacturer|model|brand|device|product|board|hardware".
func DeriveAndroid(androidID, manufacturer, model, brand, device, product, board, hardware string) string {
	parts := []string{androidID, manufacturer, model, brand, device, product, board, hardware}
	joined := strings.Join(parts, "|")
	sum := sha256.Sum256([]byte(joined))
	return hex.EncodeToString(sum[:])
}

// hashToUUID formats the first 32 hex chars of a digest as 8-4-4-4-12 UUID.
func hashToUUID(h string) string {
	if len(h) < 32 {
		h = fmt.Sprintf("%-32s", h)
	}
	h = strings.ReplaceAll(h[:32], "-", "0")
	if len(h) < 32 {
		return ""
	}
	return strings.ToUpper(fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32]))
}

// Short returns the display form (first 8 chars).
func Short(hwid string) string {
	if len(hwid) >= 8 {
		return hwid[:8]
	}
	return hwid
}
