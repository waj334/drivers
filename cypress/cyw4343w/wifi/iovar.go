package wifi

// SetIovar sets the named IOVAR on the primary interface. The returned handle
// holds the firmware response and must be closed.
func (c *Cyw4343w[HostT, CacheT]) SetIovar(name string, data []byte) (BufferHandle, error) {
	return c.iovar(0, name, true, data, 0)
}

// Iovar reads the named IOVAR from the primary interface, reserving dataLen
// bytes for the response. The returned handle must be closed.
func (c *Cyw4343w[HostT, CacheT]) Iovar(name string, dataLen int) (BufferHandle, error) {
	return c.iovar(0, name, false, nil, len(name)+1+dataLen)
}

// IovarWithParam reads the named IOVAR, passing param as the request payload.
func (c *Cyw4343w[HostT, CacheT]) IovarWithParam(name string, param []byte, dataLen int) (BufferHandle, error) {
	return c.iovar(0, name, false, param, len(name)+1+max(dataLen, len(param)))
}

// SetIovarValue sets a 32-bit IOVAR on the primary interface.
func (c *Cyw4343w[HostT, CacheT]) SetIovarValue(name string, value uint32) error {
	return c.setIovarU32(0, name, value)
}

// GetIovarValue reads a 32-bit IOVAR from the primary interface.
func (c *Cyw4343w[HostT, CacheT]) GetIovarValue(name string) (uint32, error) {
	return c.getIovarU32(0, name)
}

// GetIovarBuffer reads the named IOVAR into out and returns the number of bytes
// copied.
func (c *Cyw4343w[HostT, CacheT]) GetIovarBuffer(name string, out []byte) (int, error) {
	resp, err := c.Iovar(name, len(out))
	if err != nil {
		return 0, err
	}
	n := copy(out, resp.Data)
	resp.Close()
	return n, nil
}
