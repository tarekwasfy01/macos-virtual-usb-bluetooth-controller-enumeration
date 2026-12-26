package machost

// isSyntheticBluetoothTestID lists only identities used by this project's
// local virtual-controller experiments. The Darwin diagnostic also verifies
// that the matching IORegistry service is rooted beneath AppleUSBUserHCI,
// preventing a matching physical USB dongle from being configured or probed.
func isSyntheticBluetoothTestID(vendorID, productID uint16) bool {
	switch {
	case vendorID == 0xcafe && productID == 0x4011:
	case vendorID == 0x0a5c && (productID == 0x21e8 || productID == 0x6417 || productID == 0x217d):
	case vendorID == 0x0b05 && productID == 0x17cb:
	case vendorID == 0x0a12 && productID == 0x0001:
	case vendorID == 0x05ac && productID == 0x828d:
	default:
		return false
	}
	return true
}
