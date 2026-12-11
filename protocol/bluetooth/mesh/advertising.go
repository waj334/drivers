package mesh

// MaxAdvertisingPDU bounds one received BLE advertising PDU: a 2-byte header
// plus a 6-bit length field (at most 63 bytes of payload).
const MaxAdvertisingPDU = 2 + 63

// HandleAdvertisingPDU parses one received BLE advertising channel PDU
// (header, AdvA and AD structures) and hands every Mesh Message AD structure
// in it to HandleNetworkPDU. It returns the number of network PDUs accepted.
//
// Callers must not hold the bearer's lock: the node may relay a PDU or run
// the access callback, either of which can transmit on the same bearer.
func (node *Node[BearerT, B]) HandleAdvertisingPDU(pdu []byte) int {
	if node == nil || len(pdu) < 2 {
		return 0
	}
	pduLen := int(pdu[1] & 0x3F)
	if pduLen < 8 || 2+pduLen > len(pdu) {
		return 0
	}
	accepted := 0
	ad := pdu[8 : 2+pduLen]
	for len(ad) >= 2 {
		fieldLen := int(ad[0])
		if fieldLen == 0 || 1+fieldLen > len(ad) {
			break
		}
		if ad[1] == ADTypeMeshMessage {
			if err := node.HandleNetworkPDU(ad[2 : 1+fieldLen]); err == nil {
				accepted++
			}
		}
		ad = ad[1+fieldLen:]
	}
	return accepted
}
