// Package autostart installs boot persistence: Magisk/KernelSU service.d
// when present, otherwise /system/etc/init.d if the ROM supports it.
package autostart

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"vgw/internal/config"
)

const scriptBody = `#!/system/bin/sh
# VLESS Gateway autostart (installed by vgw autostart install)
VGW_BIN="%s"
VGW_HOME="%s"
export VGW_HOME
sleep 15
"$VGW_BIN" gateway start
`

func self() string {
	p, err := os.Executable()
	if err != nil {
		return "/data/adb/vless-gateway/bin/vgw"
	}
	return p
}

func serviceDir() string {
	if _, err := os.Stat("/data/adb/magisk"); err == nil {
		return "/data/adb/service.d"
	}
	if _, err := os.Stat("/data/adb/ksu"); err == nil {
		return "/data/adb/ksu/service.d"
	}
	if _, err := os.Stat("/data/adb/ap"); err == nil {
		return "/data/adb/service.d"
	}
	return ""
}

func initDEnabled() bool {
	out, err := exec.Command("getprop", "sys.initd").Output()
	if err == nil && strings.TrimSpace(string(out)) == "1" {
		return true
	}
	st, err := os.Stat("/system/etc/init.d")
	return err == nil && st.IsDir()
}

func Install(c *config.Config) int {
	body := fmt.Sprintf(scriptBody, self(), c.Home)
	if dir := serviceDir(); dir != "" {
		return writeScript(filepath.Join(dir, "vless-gateway.sh"), body)
	}
	if initDEnabled() {
		return writeScript("/system/etc/init.d/vless-gateway", body)
	}
	fmt.Fprintln(os.Stderr, "не найден Magisk/KernelSU и не поддерживается init.d.")
	fmt.Fprintln(os.Stderr, "Установите Magisk, либо запустите вручную после перезагрузки:")
	fmt.Fprintf(os.Stderr, "  su -c '%s gateway start'\n", self())
	return 1
}

func writeScript(path, body string) int {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err := os.WriteFile(path, []byte(body), 0755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("autostart installed:", path)
	return 0
}

func Remove(c *config.Config) int {
	removed := false
	for _, p := range []string{filepath.Join(serviceDir(), "vless-gateway.sh"), "/system/etc/init.d/vless-gateway"} {
		if p == "vless-gateway.sh" || p == "" {
			continue
		}
		if err := os.Remove(p); err == nil {
			fmt.Println("removed:", p)
			removed = true
		}
	}
	if !removed {
		fmt.Println("autostart not installed")
	}
	return 0
}

func Status(c *config.Config) int {
	if p := filepath.Join(serviceDir(), "vless-gateway.sh"); fileExists(p) {
		fmt.Println("installed (service.d):", p)
		return 0
	}
	if fileExists("/system/etc/init.d/vless-gateway") {
		fmt.Println("installed (init.d): /system/etc/init.d/vless-gateway")
		return 0
	}
	fmt.Println("not installed")
	return 1
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
