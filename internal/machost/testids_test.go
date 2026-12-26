package machost

import "testing"

func TestIsSyntheticBluetoothTestID(t *testing.T) {
	allowed := [][2]uint16{
		{0xcafe, 0x4011},
		{0x0a5c, 0x21e8}, {0x0a5c, 0x6417}, {0x0a5c, 0x217d},
		{0x0b05, 0x17cb}, {0x0a12, 0x0001}, {0x05ac, 0x828d},
	}
	for _, identity := range allowed {
		if !isSyntheticBluetoothTestID(identity[0], identity[1]) {
			t.Errorf("expected allowlisted virtual test identity %04x:%04x", identity[0], identity[1])
		}
	}
	denied := [][2]uint16{{0x8087, 0x0032}, {0x0a5c, 0xffff}, {0x0000, 0x0000}}
	for _, identity := range denied {
		if isSyntheticBluetoothTestID(identity[0], identity[1]) {
			t.Errorf("unexpectedly allowlisted %04x:%04x", identity[0], identity[1])
		}
	}
}
