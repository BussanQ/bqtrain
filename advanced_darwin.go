package main

/*
#cgo CFLAGS: -fblocks
#cgo LDFLAGS: -framework Cocoa -framework WebKit
#include <stdlib.h>
void BQOpen(const char *address, const char *script);
void BQClose(void);
void BQBadge(int count);
*/
import "C"
import (
	"bqtrain/internal/studio"
	"encoding/json"
	"unsafe"
)

// A separate WKWebView has no Wails message handlers, no native bindings and
// no shared cookies. The installed web client handles specialist workflows.
func (a *App) openAdvanced(c *studio.Client, path string) error {
	s := a.State()
	script := ""
	if s.Config.Remote == "" && s.ManagedLogin {
		access, refresh, err := c.LocalWebSession(a.ctx, s.Home)
		if err == nil && access != "" {
			values, _ := json.Marshal([]string{c.Origin, access, refresh})
			script = `(()=>{const [origin,access,refresh]=` + string(values) + `;
   if(location.origin!==origin)return;
   localStorage.setItem('unsloth_auth_token',access);
   localStorage.setItem('unsloth_auth_refresh_token',refresh);
   localStorage.setItem('unsloth_auth_must_change_password','false');
   localStorage.setItem('unsloth_auth_session_mark',String(Date.now()));
   })()`
		}
	}
	url, js := C.CString(c.Origin+path), C.CString(script)
	defer C.free(unsafe.Pointer(url))
	defer C.free(unsafe.Pointer(js))
	C.BQOpen(url, js)
	return nil
}
func closeAdvanced() { C.BQClose() }

func (a *App) NotificationCount(count int) { C.BQBadge(C.int(max(0, min(count, 99)))) }
