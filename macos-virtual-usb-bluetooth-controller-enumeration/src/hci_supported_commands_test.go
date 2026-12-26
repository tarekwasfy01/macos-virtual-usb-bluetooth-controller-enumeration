package main

import "testing"

func TestSupportedCommandBitmapIsConservativeAndUsesSpecBitPositions(t *testing.T) {
	bitmap := supportedCommandBitmap()
	if got := len(bitmap); got != 64 {
		t.Fatalf("supported command bitmap length = %d, want 64", got)
	}
	want := map[[2]byte]bool{
		{0, 6}:  true, // HCI_Change_Connection_Packet_Type
		{4, 7}:  true, // HCI_Role_Discovery
		{5, 1}:  true, // HCI_Read_Link_Policy_Settings
		{5, 2}:  true, // HCI_Write_Link_Policy_Settings
		{5, 6}:  true, // HCI_Set_Event_Mask is mandatory and implemented
		{5, 7}:  true, // HCI_Reset
		{7, 1}:  true, // HCI_Read_Local_Name
		{14, 3}: true, // HCI_Read_Local_Version_Information
		{14, 5}: true, // HCI_Read_Local_Supported_Features
		{14, 6}: true, // HCI_Read_Local_Extended_Features
		{14, 7}: true, // HCI_Read_Buffer_Size
		{15, 1}: true, // HCI_Read_BD_ADDR
		{18, 2}: true, // HCI_Read_Default_Erroneous_Data_Reporting
		{18, 3}: true, // HCI_Write_Default_Erroneous_Data_Reporting
		{17, 6}: true, // HCI_Write_Simple_Pairing_Mode
		{22, 2}: true, // HCI_Set_Event_Mask_Page_2
		{25, 0}: true, // HCI_LE_Set_Event_Mask
		{25, 1}: true, // HCI_LE_Read_Buffer_Size [v1]
		{25, 2}: true, // HCI_LE_Read_Local_Supported_Features_Page_0
		{28, 3}: true, // HCI_LE_Read_Supported_States
		{26, 6}: true, // HCI_LE_Read_Filter_Accept_List_Size
		{24, 6}: true, // HCI_Write_LE_Host_Support (0x0C6D)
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

func TestGenericProfileAnswersLEReadFilterAcceptListSize(t *testing.T) {
	var got []byte
	hci := NewHCIController("02:00:00:00:00:01", "test", "", false, nil,
		func(packet []byte) { got = append([]byte(nil), packet...) }, nil, nil)
	hci.HandleCommand([]byte{0x0F, 0x20, 0x00})
	want := []byte{0x0E, 0x05, 0x01, 0x0F, 0x20, 0x00, 0x40}
	if len(got) != len(want) {
		t.Fatalf("LE Read Filter Accept List Size event length = %d, want %d: % X", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("LE Read Filter Accept List Size event = % X, want % X", got, want)
		}
	}
}

func TestGenericProfileAnswersLEReadSupportedStates(t *testing.T) {
	var got []byte
	hci := NewHCIController("02:00:00:00:00:01", "test", "", false, nil,
		func(packet []byte) { got = append([]byte(nil), packet...) }, nil, nil)
	hci.HandleCommand([]byte{0x1C, 0x20, 0x00})
	want := []byte{0x0E, 0x0C, 0x01, 0x1C, 0x20, 0x00, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x03, 0x00, 0x00}
	if len(got) != len(want) {
		t.Fatalf("LE Read Supported States event length = %d, want %d: % X", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("LE Read Supported States event = % X, want % X", got, want)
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
