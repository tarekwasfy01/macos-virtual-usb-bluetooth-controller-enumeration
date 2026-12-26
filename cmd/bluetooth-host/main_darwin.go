//go:build darwin && cgo

package main

/*
#include <stdlib.h>
*/
import "C"

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"sync"
	"time"
	"unsafe"

	"bluetoothaudiocables/internal/machost"
)

var host struct {
	sync.Mutex
	runtimes []*machost.Runtime
	logFile  *os.File
}

//export VSPCSetLog
func VSPCSetLog(path *C.char) *C.char {
	host.Lock()
	defer host.Unlock()
	if len(host.runtimes) != 0 {
		return respond(fmt.Errorf("cannot change host log during an active attachment"))
	}
	f, err := os.OpenFile(C.GoString(path), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return respond(err)
	}
	log.SetOutput(f)
	if host.logFile != nil {
		host.logFile.Close()
	}
	host.logFile = f
	log.Printf("Bluetooth USB host diagnostic session started")
	return respond(nil)
}

type reply struct {
	Error string `json:"error,omitempty"`
}

func respond(err error) *C.char {
	var r reply
	if err != nil {
		r.Error = err.Error()
	}
	data, _ := json.Marshal(r)
	return C.CString(string(data))
}

//export VSPCStart
func VSPCStart(address, busID *C.char) *C.char {
	server := strings.TrimSpace(C.GoString(address))
	id := strings.TrimSpace(C.GoString(busID))
	if server == "" || id != "1-1" {
		return respond(fmt.Errorf("a USB/IP server and Bluetooth bus ID 1-1 are required"))
	}
	host.Lock()
	defer host.Unlock()
	if len(host.runtimes) != 0 {
		return respond(fmt.Errorf("Bluetooth controller already attached"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	runtimes, _, err := machost.StartImportedDevicesAt(ctx, []machost.ImportedDevice{{Server: server, BusID: id}})
	if err != nil {
		return respond(err)
	}
	host.runtimes = runtimes
	return respond(nil)
}

//export VSPCStop
func VSPCStop() *C.char {
	host.Lock()
	defer host.Unlock()
	var err error
	if len(host.runtimes) > 0 {
		err = host.runtimes[0].Close()
	}
	host.runtimes = nil
	return respond(err)
}

//export VSPCFree
func VSPCFree(value *C.char) { C.free(unsafe.Pointer(value)) }

func main() {}
