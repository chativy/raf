package mountfs

import "testing"

func TestRAFVolumeNameIncludesMountBasename(t *testing.T) {
	for mountpoint, expected := range map[string]string{
		"/Users/quho/test/raf/mount":   "RAF (mount)",
		"/Users/quho/test/raf/mount-a": "RAF (mount-a)",
		"/":                            "RAF",
	} {
		if value := rafVolumeName(mountpoint); value != expected {
			t.Fatalf("mountpoint %q volume name = %q, want %q", mountpoint, value, expected)
		}
	}
}
