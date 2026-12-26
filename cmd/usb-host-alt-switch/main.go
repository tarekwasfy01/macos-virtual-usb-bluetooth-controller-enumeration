package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"

	"bluetoothaudiocables/internal/machost"
)

func main() {
	vidText := flag.String("vid", "0xcafe", "synthetic USB Bluetooth controller vendor ID")
	pidText := flag.String("pid", "0x4011", "synthetic USB Bluetooth controller product ID")
	config := flag.Uint("configuration", 1, "USB configuration value")
	flag.Parse()
	vid, err := parseID(*vidText)
	if err != nil {
		fail("invalid --vid: %v", err)
	}
	pid, err := parseID(*pidText)
	if err != nil {
		fail("invalid --pid: %v", err)
	}
	if *config == 0 || *config > 255 {
		fail("--configuration must be between 1 and 255")
	}
	report, err := machost.SelectUSBHostBulkAlternate(vid, pid, uint8(*config))
	if report != nil {
		encoded, marshalErr := json.MarshalIndent(report, "", "  ")
		if marshalErr != nil {
			fail("encode result: %v", marshalErr)
		}
		fmt.Println(string(encoded))
	}
	if err != nil {
		fail("host-side Bulk Serialization switch failed: %v", err)
	}
}

func parseID(value string) (uint16, error) {
	parsed, err := strconv.ParseUint(value, 0, 16)
	return uint16(parsed), err
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
