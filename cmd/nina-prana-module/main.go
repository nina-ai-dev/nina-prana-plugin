//go:build wasip1

// nina-prana-module is the prana plugin as a WASM module in Nina's own process (nina-live wasmplug/ABI.md): its
// exports for her, her facilities as package pmod's Host. Its buffers are made once; no call allocates.
package main

import (
	"errors"
	"runtime"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"github.com/nina-ai-dev/nina-prana-plugin/pmod"
)

func main() {} // a reactor: Nina calls its exports

var (
	in  [64 << 10]byte // Nina writes a request here (nina_in)
	out [64 << 10]byte // an answer
	why [1 << 10]byte  // a facility's reason
	p   = &pmod.Plugin{H: host{}}
)

func ptr(b []byte) uint32 {
	if cap(b) == 0 {
		return 0
	}
	return uint32(uintptr(unsafe.Pointer(unsafe.SliceData(b[:1]))))
}

func sptr(s string) uint32 { return uint32(uintptr(unsafe.Pointer(unsafe.StringData(s)))) }

func answer(b []byte) uint64 { return uint64(ptr(out[:]))<<32 | uint64(copy(out[:], b)) }

func fail(reason string) uint64 {
	return 1<<63 | uint64(ptr(out[:]))<<32 | uint64(copy(out[:], reason))
}

//go:wasmexport nina_in
func ninaIn(n uint32) uint32 {
	if int(n) > len(in) {
		return 0
	}
	return ptr(in[:])
}

//go:wasmexport nina_start
func ninaStart() uint64 {
	if err := p.Start(); err != nil {
		return fail("its settings: " + err.Error())
	}
	return answer(nil)
}

//go:wasmexport nina_tick
func ninaTick(now int64) { p.Tick(time.UnixMilli(now)) }

//go:wasmexport nina_tool
func ninaTool(nlen, alen uint32) uint64 {
	if int(nlen+alen) > len(in) {
		return fail("its call is larger than its buffer")
	}
	text, err := p.Tool(string(in[:nlen]), in[nlen:nlen+alen])
	if err != nil {
		return fail(err.Error())
	}
	return answer([]byte(text))
}

//go:wasmexport nina_recv
func ninaRecv(id, kind, n uint32) uint64 {
	p.Recv(id, int(kind), in[:n])
	return answer(nil)
}

//go:wasmexport nina_ui
func ninaUI(n uint32) uint64 {
	req := in[:n]
	line := req
	for i, c := range req {
		if c == '\n' {
			line, req = req[:i], req[i+1:]
			break
		}
	}
	method, path := line, line[:0]
	for i, c := range line {
		if c == ' ' {
			method, path = line[:i], line[i+1:]
			break
		}
	}
	code, body := p.UI(string(method), string(path), req)
	o := strconv.AppendInt(out[:0], int64(code), 10)
	o = append(o, '\n')
	if len(o)+len(body) > len(out) {
		return fail("its answer is larger than its buffer")
	}
	o = append(o, body...)
	return uint64(ptr(out[:]))<<32 | uint64(len(o))
}

//go:wasmimport nina json
func hostJSON(docP, docN, pathP, pathN, outP, outCap uint32) int32

//go:wasmimport nina http_start
func hostHTTPStart(reqP, reqN, outP, outCap uint32) int32

//go:wasmimport nina tell
func hostTell(actP, actN, argP, argN, outP, outCap uint32) int32

//go:wasmimport nina data_get
func hostDataGet(nameP, nameN, outP, outCap uint32) int32

//go:wasmimport nina data_set
func hostDataSet(nameP, nameN, inP, inN uint32) int32

//go:wasmimport nina home
func hostHome(qP, qN, outP, outCap uint32) int32

//go:wasmimport nina host
func hostHost(qP, qN, outP, outCap uint32) int32

//go:wasmimport nina log
func hostLog(p, n uint32)

type host struct{}

func n32(b []byte) uint32 { return uint32(len(b)) }

func result(n int32, buf []byte) (int, error) {
	if n < 0 {
		return 0, errors.New(string(buf[:min(int(-n), len(buf))]))
	}
	return int(n), nil
}

func (host) JSON(doc []byte, path string, o []byte) (int, error) {
	n := hostJSON(ptr(doc), n32(doc), sptr(path), uint32(len(path)), ptr(o), n32(o))
	runtime.KeepAlive(doc)
	runtime.KeepAlive(path)
	return result(n, o)
}

func (host) HTTPStart(req []byte) (uint32, error) {
	n := hostHTTPStart(ptr(req), n32(req), ptr(why[:]), n32(why[:]))
	runtime.KeepAlive(req)
	id, err := result(n, why[:])
	return uint32(id), err
}

func (host) Tell(action string, arg []byte) error {
	_, err := result(hostTell(sptr(action), uint32(len(action)), ptr(arg), n32(arg), ptr(why[:]), n32(why[:])), why[:])
	runtime.KeepAlive(arg)
	return err
}

func (host) DataGet(name string, o []byte) (int, error) {
	n := hostDataGet(sptr(name), uint32(len(name)), ptr(o), n32(o))
	runtime.KeepAlive(name)
	return result(n, o)
}

func (host) DataSet(name string, b []byte) error {
	n := hostDataSet(sptr(name), uint32(len(name)), ptr(b), n32(b))
	runtime.KeepAlive(name)
	runtime.KeepAlive(b)
	if n < 0 {
		return errors.New(name + " was not kept (her log says why)")
	}
	return nil
}

func (host) Home(q string, o []byte) (int, error) {
	return result(hostHome(sptr(q), uint32(len(q)), ptr(o), n32(o)), o)
}

func (host) Machine(q string, o []byte) (int, error) {
	return result(hostHost(sptr(q), uint32(len(q)), ptr(o), n32(o)), o)
}

func (host) Env(k string) string { v, _ := syscall.Getenv(k); return v }

func (host) Log(line string) { hostLog(sptr(line), uint32(len(line))) }
