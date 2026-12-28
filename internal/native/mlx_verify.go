package native

import (
	"encoding/binary"
	"io"
	"os"
	"os/exec"
)

// A verification round evaluates [last, draft...] on the target in one
// pass. Only the matching prefix and the target's next token are committed.
// The draft cache lags the target by one input, including after a full hit.
func verifyMLXBlock(proposed, target []uint32, limit int) [4]byte {
	n := len(proposed)
	matched := 0
	for matched < n && proposed[matched] == target[matched] {
		matched++
	}
	next := n
	if matched == n {
		next = min(limit, n+1)
	} else if matched*2 < n {
		next = max(1, n/2)
	}
	return [4]byte{byte(matched), byte(n - matched), byte(max(0, n-matched-1)), byte(next)}
}

// Fixed-size replies and bounded token IDs only. The private pipes are
// inherited by this resident, never exposed on the HTTP server.
func serveMLXVerification(in io.Reader, out io.Writer, depth int) {
	var header [1]byte
	var ids [33]uint32
	for {
		if _, e := io.ReadFull(in, header[:]); e != nil {
			return
		}
		n := int(header[0])
		if n < 1 || n > depth || n > 16 {
			return
		}
		if binary.Read(in, binary.LittleEndian, ids[:2*n+1]) != nil {
			return
		}
		reply := verifyMLXBlock(ids[:n], ids[n:2*n+1], depth)
		if _, e := out.Write(reply[:]); e != nil {
			return
		}
	}
}

func attachMLXVerification(cmd *exec.Cmd, depth int) (func(), error) {
	in, send, e := os.Pipe()
	if e != nil {
		return nil, e
	}
	recv, out, e := os.Pipe()
	if e != nil {
		in.Close()
		send.Close()
		return nil, e
	}
	cmd.ExtraFiles = []*os.File{send, recv}
	go func() {
		defer in.Close()
		defer out.Close()
		serveMLXVerification(in, out, depth)
	}()
	// Close both child-side handles in the parent after Start, including on
	// failure. Worker exit or cancellation then closes the protocol at EOF.
	return func() { send.Close(); recv.Close() }, nil
}
