//go:build windows

package app

// Talks to the Discord app on this PC through its local named pipe.

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

type discordClient struct {
	clientID string
	h        syscall.Handle
	nonce    int
}

func (d *discordClient) Connected() bool { return d.h != 0 }

func (d *discordClient) Close() {
	if d.h != 0 {
		syscall.CloseHandle(d.h)
		d.h = 0
	}
}

func (d *discordClient) write(b []byte) error {
	for len(b) > 0 {
		var n uint32
		if err := syscall.WriteFile(d.h, b, &n, nil); err != nil {
			return err
		}
		b = b[n:]
	}
	return nil
}

func (d *discordClient) readFull(b []byte) error {
	for len(b) > 0 {
		var n uint32
		if err := syscall.ReadFile(d.h, b, &n, nil); err != nil {
			return err
		}
		if n == 0 {
			return errors.New("pipe closed")
		}
		b = b[n:]
	}
	return nil
}

func (d *discordClient) available() (uint32, error) {
	var avail uint32
	r, _, err := pPeekNamedPipe.Call(uintptr(d.h), 0, 0, 0, uintptr(unsafe.Pointer(&avail)), 0)
	if r == 0 {
		return 0, err
	}
	return avail, nil
}

// readFrame waits up to timeout for one reply. Reading only when data is
// waiting keeps us from ever blocking on the pipe.
func (d *discordClient) readFrame(timeout time.Duration) (uint32, []byte, error) {
	deadline := time.Now().Add(timeout)
	for {
		n, err := d.available()
		if err != nil {
			return 0, nil, err
		}
		if n >= 8 {
			break
		}
		if time.Now().After(deadline) {
			return 0, nil, errors.New("no reply from Discord")
		}
		time.Sleep(50 * time.Millisecond)
	}
	hdr := make([]byte, 8)
	if err := d.readFull(hdr); err != nil {
		return 0, nil, err
	}
	op, size, err := decodeHeader(hdr)
	if err != nil {
		return 0, nil, err
	}
	body := make([]byte, size)
	if size > 0 {
		if err := d.readFull(body); err != nil {
			return 0, nil, err
		}
	}
	return op, body, nil
}

// Connect finds Discord's pipe and does the handshake.
func (d *discordClient) Connect() error {
	d.Close()
	var lastErr error = errors.New("Discord is not running")
	for i := 0; i < 10; i++ {
		name := `\\.\pipe\discord-ipc-` + strconv.Itoa(i)
		h, err := syscall.CreateFile(utf16Ptr(name), syscall.GENERIC_READ|syscall.GENERIC_WRITE,
			0, nil, syscall.OPEN_EXISTING, 0, 0)
		if err != nil {
			continue
		}
		d.h = h
		frame, _ := encodeFrame(opHandshake, map[string]interface{}{"v": 1, "client_id": d.clientID})
		if err := d.write(frame); err != nil {
			d.Close()
			lastErr = err
			continue
		}
		op, body, err := d.readFrame(5 * time.Second)
		if err != nil {
			d.Close()
			lastErr = err
			continue
		}
		if op == opClose {
			d.Close()
			return fmt.Errorf("Discord refused the connection (check client_id in settings.ini): %s", body)
		}
		if isReady(body) {
			return nil
		}
		d.Close()
		lastErr = fmt.Errorf("unexpected reply: %s", body)
	}
	return lastErr
}

// SetActivity shows (or with act == nil, clears) the status.
func (d *discordClient) SetActivity(act map[string]interface{}) error {
	if d.h == 0 {
		return errors.New("not connected")
	}
	d.nonce++
	frame, err := encodeFrame(opFrame, setActivityPayload(os.Getpid(), act, strconv.Itoa(d.nonce)))
	if err != nil {
		return err
	}
	if err := d.write(frame); err != nil {
		d.Close()
		return err
	}
	op, body, err := d.readFrame(5 * time.Second)
	if err != nil {
		d.Close()
		return err
	}
	if op == opClose {
		d.Close()
		return fmt.Errorf("Discord closed the connection: %s", body)
	}
	if msg := responseError(body); msg != "" {
		return errors.New("Discord: " + msg)
	}
	return nil
}
