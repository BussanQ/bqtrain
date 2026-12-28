//go:build windows && cgo

package main

/*
#cgo LDFLAGS: -luser32
#include <windows.h>
#include <string.h>

static int bq_put_png(const void *data, size_t size) {
    DWORD pid = 0;
    HWND owner = GetForegroundWindow();
    if (!owner || !GetWindowThreadProcessId(owner, &pid) || pid != GetCurrentProcessId()) return 0;
    UINT format = RegisterClipboardFormatW(L"PNG");
    if (!format) return 0;
    HGLOBAL block = GlobalAlloc(GMEM_MOVEABLE, size);
    if (!block) return 0;
    void *dst = GlobalLock(block);
    if (!dst) { GlobalFree(block); return 0; }
    memcpy(dst, data, size);
    GlobalUnlock(block);
    if (!OpenClipboard(owner)) { GlobalFree(block); return 0; }
    int ok = EmptyClipboard() && SetClipboardData(format, block) != NULL;
    CloseClipboard();
    if (!ok) GlobalFree(block);
    return ok;
}
*/
import "C"
import "unsafe"

func copyImagePNG(raw []byte) error {
	if len(raw) == 0 || C.bq_put_png(unsafe.Pointer(&raw[0]), C.size_t(len(raw))) == 0 {
		return imageClipboardUnavailable
	}
	return nil
}
