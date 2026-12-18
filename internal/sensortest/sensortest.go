// Package sensortest creates fake 1-Wire sysfs trees for tests.
package sensortest

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Dir creates an empty fake sysfs root.
func Dir(t testing.TB) string {
	t.Helper()

	return t.TempDir()
}

// SetTemperature writes the kernel's temperature attribute (millidegrees).
func SetTemperature(t testing.TB, root, id string, milli int) {
	t.Helper()
	write(t, root, id, "temperature", fmt.Sprintf("%d\n", milli))
}

// SetW1Slave writes the legacy w1_slave file.
func SetW1Slave(t testing.TB, root, id string, milli int, crcOK bool) {
	t.Helper()

	crc := "YES"
	if !crcOK {
		crc = "NO"
	}

	write(t, root, id, "w1_slave", fmt.Sprintf(
		"73 01 4b 46 7f ff 0c 10 85 : crc=85 %s\n73 01 4b 46 7f ff 0c 10 85 t=%d\n", crc, milli))
}

// SetAttr writes a driver attribute (e.g. resolution or ext_power).
func SetAttr(t testing.TB, root, id, name, value string) {
	t.Helper()
	write(t, root, id, name, value+"\n")
}

func write(t testing.TB, root, id, name, content string) {
	t.Helper()

	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
