//go:build darwin && cgo

package machost

import (
	"context"
	"testing"
	"time"
)

func TestEndpointResponseOrderIsFIFOPerEndpoint(t *testing.T) {
	var order endpointResponseOrder
	previous1, release1 := order.enqueue(0)
	previous2, release2 := order.enqueue(0)
	previous3, release3 := order.enqueue(0)
	otherPrevious, releaseOther := order.enqueue(1)
	defer release1()
	defer release2()
	defer release3()
	defer releaseOther()

	if previous1 != nil || otherPrevious != nil {
		t.Fatal("first command on an endpoint unexpectedly had a predecessor")
	}
	if previous2 == nil || previous3 == nil {
		t.Fatal("later commands did not capture a predecessor")
	}

	completed := make(chan int, 2)
	go func() {
		<-previous2
		completed <- 2
	}()
	go func() {
		<-previous3
		completed <- 3
	}()
	select {
	case got := <-completed:
		t.Fatalf("command %d advanced before the first response", got)
	case <-time.After(10 * time.Millisecond):
	}

	release1()
	select {
	case got := <-completed:
		if got != 2 {
			t.Fatalf("command %d advanced before command 2", got)
		}
	case <-time.After(time.Second):
		t.Fatal("second command did not advance after first response")
	}
	release2()
	select {
	case got := <-completed:
		if got != 3 {
			t.Fatalf("command %d advanced after the wrong predecessor", got)
		}
	case <-time.After(time.Second):
		t.Fatal("third command did not advance after second response")
	}
}

func TestStartImportedDevicesEnforcesRootPortLimit(t *testing.T) {
	if _, _, err := StartImportedDevices(context.Background(), "", nil); err == nil {
		t.Fatal("expected empty device list to be rejected")
	}
	tooMany := make([]string, 16)
	if _, _, err := StartImportedDevices(context.Background(), "", tooMany); err == nil {
		t.Fatal("expected more than 15 root ports to be rejected")
	}
}

func TestRuntimeWaitForDeviceReady(t *testing.T) {
	state := &runtimeState{deviceReady: make(chan struct{}), endpointChanged: make(chan struct{}, 1), configured: func() bool { return true }}
	runtime := &Runtime{state: state}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	go func() { time.Sleep(time.Millisecond); close(state.deviceReady) }()
	if err := runtime.WaitForDeviceReady(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeWaitForDeviceReadyWaitsForEndpointActivityToSettle(t *testing.T) {
	state := &runtimeState{
		deviceReady:      make(chan struct{}),
		endpointChanged:  make(chan struct{}, 1),
		requiredEndpoint: []uint8{0x83, 0x01, 0x82},
		createdEndpoint:  map[uint8]bool{},
		endpointSettle:   20 * time.Millisecond,
		configured:       func() bool { return true },
	}
	runtime := &Runtime{state: state}
	close(state.deviceReady)
	result := make(chan error, 1)
	go func() { result <- runtime.WaitForDeviceReady(context.Background()) }()
	select {
	case err := <-result:
		t.Fatalf("returned before all endpoints were created: %v", err)
	case <-time.After(10 * time.Millisecond):
	}
	state.mu.Lock()
	state.createdEndpoint[0x83] = true
	state.mu.Unlock()
	state.endpointChanged <- struct{}{}
	select {
	case err := <-result:
		t.Fatalf("returned before the endpoint activity settled: %v", err)
	case <-time.After(5 * time.Millisecond):
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("did not return after all default endpoints were created")
	}
}

func TestRuntimeWaitForDeviceReadyHonorsContext(t *testing.T) {
	runtime := &Runtime{state: &runtimeState{deviceReady: make(chan struct{}), endpointChanged: make(chan struct{}, 1)}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runtime.WaitForDeviceReady(ctx); err != context.Canceled {
		t.Fatalf("got %v, want context canceled", err)
	}
}
