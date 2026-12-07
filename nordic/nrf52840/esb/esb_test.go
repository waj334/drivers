package esb

import "testing"

func TestESBPCFAndAddressBitReversal(t *testing.T) {
	for pid := uint8(0); pid < 4; pid++ {
		for _, noAck := range []bool{false, true} {
			s1 := PackS1(pid, noAck, true)
			gotPID, gotNoAck := UnpackS1(s1, true)
			if gotPID != pid || gotNoAck != noAck {
				t.Fatalf("PackS1/UnpackS1(%d, %v) = (%d, %v)", pid, noAck, gotPID, gotNoAck)
			}
		}
	}

	// Non-selective auto-ack forces NO_ACK bit to 0.
	s1 := PackS1(2, true, false)
	gotPID, gotNoAck := UnpackS1(s1, false)
	if gotPID != 2 || gotNoAck {
		t.Fatalf("non-selective PackS1/UnpackS1 = (%d, %v), want (2, false)", gotPID, gotNoAck)
	}

	// Default 0xE7 (1110_0111) reversed is 0xE7 (1110_0111); 0xC2 (1100_0010) reversed is 0x43 (0100_0011).
	if got := ReverseBits8(0xE7); got != 0xE7 {
		t.Fatalf("ReverseBits8(0xE7) = 0x%02x, want 0xE7", got)
	}
	if got := ReverseBits8(0xC2); got != 0x43 {
		t.Fatalf("ReverseBits8(0xC2) = 0x%02x, want 0x43", got)
	}
	addr := DefaultPipeAddresses()
	if base1 := EncodeBaseAddress(addr.BaseAddr1, 4); base1 != 0x43434343 {
		t.Fatalf("EncodeBaseAddress(C2:C2:C2:C2) = 0x%08x, want 0x43434343", base1)
	}
}
