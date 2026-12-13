package main

import "testing"

func TestSupportedCommandBitmapIsConservativeAndUsesSpecBitPositions(t *testing.T) {
	bitmap := supportedCommandBitmap()
	if got := len(bitmap); got != 64 {
		t.Fatalf("supported command bitmap length = %d, want 64", got)
	}
	want := map[[2]byte]bool{
		{5, 7}:  true, // HCI_Reset
		{7, 1}:  true, // HCI_Read_Local_Name
		{14, 3}: true, // HCI_Read_Local_Version_Information
		{14, 5}: true, // HCI_Read_Local_Supported_Features
		{14, 6}: true, // HCI_Read_Local_Extended_Features
		{14, 7}: true, // HCI_Read_Buffer_Size
		{15, 1}: true, // HCI_Read_BD_ADDR
		{25, 1}: true, // HCI_LE_Read_Buffer_Size [v1]
		{25, 2}: true, // HCI_LE_Read_Local_Supported_Features_Page_0
	}
	for octet, value := range bitmap {
		for bit := byte(0); bit < 8; bit++ {
			key := [2]byte{byte(octet), bit}
			got := value&(1<<bit) != 0
			if got != want[key] {
				t.Errorf("supported bit octet %d bit %d = %t, want %t", octet, bit, got, want[key])
			}
		}
	}
}

func TestReadLocalSupportedCommandsReturnsConservativeBitmap(t *testing.T) {
	var got []byte
	hci := NewHCIController("02:00:00:00:00:01", "test", "", false, nil,
		func(packet []byte) { got = append([]byte(nil), packet...) }, nil, nil)
	hci.HandleCommand([]byte{0x02, 0x10, 0x00})
	if len(got) != 2+4+64 || got[0] != 0x0E || got[1] != 68 || got[2] != 1 || got[3] != 0x02 || got[4] != 0x10 || got[5] != 0 {
		t.Fatalf("unexpected Read Local Supported Commands event header/length: % X", got[:min(len(got), 8)])
	}
	want := supportedCommandBitmap()
	for i, b := range want {
		if got[6+i] != b {
			t.Fatalf("supported command octet %d = 0x%02X, want 0x%02X", i, got[6+i], b)
		}
	}
}
