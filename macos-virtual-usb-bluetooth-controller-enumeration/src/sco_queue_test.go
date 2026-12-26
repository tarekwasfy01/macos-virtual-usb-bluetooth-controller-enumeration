package main

import (
	"bytes"
	"testing"
)

func TestBulkSCODropPreservesControlPackets(t *testing.T) {
	d := &virtualUSBDevice{bulkSerialized: true, queues: make(map[uint32][][]byte)}
	d.enqueueLocked(2, []byte{0x04, 0x11})
	d.enqueueLocked(2, []byte{0x02, 0x22})
	for i := 0; i < maxQueuedSCOPackets; i++ {
		d.enqueueLocked(2, []byte{0x03, byte(i)})
	}
	d.enqueueLocked(2, []byte{0x03, 0xff})
	q := d.queues[2]
	if len(q) != maxQueuedSCOPackets+2 || !bytes.Equal(q[0], []byte{0x04, 0x11}) ||
		!bytes.Equal(q[1], []byte{0x02, 0x22}) || !bytes.Equal(q[2], []byte{0x03, 1}) ||
		!bytes.Equal(q[len(q)-1], []byte{0x03, 0xff}) || d.audioQueueDrops != 1 {
		t.Fatalf("unexpected queue after SCO eviction: %x drops=%d", q, d.audioQueueDrops)
	}
}
