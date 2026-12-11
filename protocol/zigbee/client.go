package zigbee

import "sync"

// Client sends ZCL commands through any APSData backend, so the same
// application code runs on the host node and on a network co-processor.
type Client[A APSData] struct {
	aps A
	mu  sync.Mutex
	seq uint8
}

// NewClient returns a ZCL client over aps.
func NewClient[A APSData](aps A) *Client[A] { return &Client[A]{aps: aps} }

// SendZCL encodes zcl (assigning a sequence number when SeqNum is 0) and
// sends it to dst:dstEndpoint in one APS data request.
func (c *Client[A]) SendZCL(dst Dest, dstEndpoint uint8, profileID, clusterID uint16, zcl ZCLFrame, opts TxOptions) error {
	if zcl.SeqNum == 0 {
		c.mu.Lock()
		c.seq++
		zcl.SeqNum = c.seq
		c.mu.Unlock()
	}
	var buf [96]byte
	n, err := EncodeZCLFrame(&zcl, buf[:])
	if err != nil {
		return err
	}
	req := DataRequest{
		Dst:         dst,
		DstEndpoint: dstEndpoint,
		ProfileID:   profileID,
		ClusterID:   clusterID,
		Options:     opts,
		Payload:     buf[:n],
	}
	return c.aps.SendAPSData(&req)
}

// SendOnOff sends a ZCL On/Off cluster command (ZCLCmdOnOffOff, On or
// Toggle) under the Home Automation profile.
func (c *Client[A]) SendOnOff(dst Dest, dstEndpoint uint8, cmd uint8) error {
	return c.SendZCL(dst, dstEndpoint, ProfileHomeAutomation, ClusterOnOff, ZCLFrame{
		ClusterSpecific:        true,
		DisableDefaultResponse: true,
		CommandID:              cmd,
	}, 0)
}
