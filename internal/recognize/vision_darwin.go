//go:build darwin && cgo

package recognize

/*
#cgo LDFLAGS: -framework Foundation -framework CoreGraphics -framework ImageIO -framework Vision
#include <stdlib.h>
char *bqReadDocument(const void *bytes, size_t length, int page, const char* language);
int bqDocumentPages(const void *bytes, size_t length);
char *bqVisionLanguages(void);
*/
import "C"
import (
	"context"
	"encoding/json"
	"errors"
	"unsafe"
)

func nativeLanguages() []string {
	p := C.bqVisionLanguages()
	if p == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(p))
	var langs []string
	_ = json.Unmarshal([]byte(C.GoString(p)), &langs)
	return langs
}

func nativePageCount(raw []byte) int {
	if len(raw) == 0 {
		return 0
	}
	return int(C.bqDocumentPages(unsafe.Pointer(&raw[0]), C.size_t(len(raw))))
}
func nativeRead(ctx context.Context, raw []byte, page int, language string) ([]Box, error) {
	if len(raw) == 0 {
		return nil, errors.New("识别文件为空")
	}
	lang := C.CString(language)
	defer C.free(unsafe.Pointer(lang))
	p := C.bqReadDocument(unsafe.Pointer(&raw[0]), C.size_t(len(raw)), C.int(page), lang)
	if p == nil {
		return nil, errors.New("本机 Vision 无法读取此页，请检查图片、PDF 或语言")
	}
	defer C.free(unsafe.Pointer(p))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var out []Box
	if e := json.Unmarshal([]byte(C.GoString(p)), &out); e != nil {
		return nil, e
	}
	return out, nil
}
