package mountfs

import "testing"

func TestMountVolumeNameUsesMountBasename(t *testing.T) {
	for mountpoint, expected := range map[string]string{
		"/Users/quho/test/raf/mount":   "mount",
		"/Users/quho/test/raf/mount-a": "mount-a",
		"/":                            "RAF",
	} {
		if value := mountVolumeName(mountpoint); value != expected {
			t.Fatalf("mountpoint %q volume name = %q, want %q", mountpoint, value, expected)
		}
	}
}
