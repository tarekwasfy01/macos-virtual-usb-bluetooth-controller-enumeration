package main

import (
	"encoding/binary"
	"testing"
)

func TestHighSpeedBluetoothConfiguration(t *testing.T) {
	full := withoutIntelIdleSCOEndpoints(intel80870032ReferenceConfigurationWithBulkSerializationAlt())
	high := highSpeedBluetoothConfiguration(full)
	if int(binary.LittleEndian.Uint16(high[2:4])) != len(high) {
		t.Fatal("invalid total length")
	}
	for off := 9; off < len(high); {
		n := int(high[off])
		if n < 2 || off+n > len(high) {
			t.Fatal("invalid descriptor")
		}
		if high[off+1] == 5 {
			kind := high[off+3] & 3
			if kind == 2 && binary.LittleEndian.Uint16(high[off+4:]) != 512 {
				t.Fatal("invalid high-speed bulk size")
			}
			if (kind == 1 || kind == 3) && high[off+6] != 4 {
				t.Fatal("invalid periodic interval")
			}
		}
		off += n
	}
}
