package native

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goitalic"
	"golang.org/x/image/font/gofont/gomono"
	"golang.org/x/image/font/gofont/goregular"
)

func TestAppearanceThemes(t *testing.T) {
	s := testService(t)
	const route = "/api/settings/appearance"
	first := mediaResponse(t, s, "GET", route, nil)
	if first["revision"] != "" || obj(first["settings"])["theme"] != "system" {
		t.Fatal(first)
	}
	for _, input := range []M{{"light_accent": "url(javascript:bad)"}, {"scale": 30}, {"sidebar": []string{"train", "train"}}, {"code_font": "device:bad()"}, {"background": true}, {"theme": "bad"}, {"season_pack": "unknown"}, {"season_snow": "yes"}, {"font": "../outside"}} {
		mediaCall(t, s, "PUT", route, M{"revision": "", "settings": input}, 400)
	}
	var current = first
	upload := func(kind string, b []byte, name string, status int) M {
		t.Helper()
		path := route + "/asset?kind=" + kind + "&name=" + url.QueryEscape(name) + "&revision=" + str(current, "revision")
		if status != 200 {
			mediaCall(t, s, "POST", path, b, status)
			return nil
		}
		current = mediaResponse(t, s, "POST", path, b)
		return current
	}
	upload("font", []byte("fake font"), "test.ttf", 400)
	upload("font", goregular.TTF, "../demo.ttf", 200)
	font := obj(list(current["assets"])[0])
	if font["name"] != "demo.ttf" {
		t.Fatal(font)
	}
	upload("font", goregular.TTF, "demo2.ttf", 200)
	if len(list(current["assets"])) != 1 {
		t.Fatal("duplicate font")
	}
	upload("font", gobold.TTF, "b.ttf", 200)
	upload("font", gomono.TTF, "c.ttf", 200)
	upload("font", goitalic.TTF, "d.ttf", 400)
	upload("background", []byte("<svg/>"), "bad.svg", 400)
	var img bytes.Buffer
	source := image.NewRGBA(image.Rect(0, 0, 52, 36))
	source.Set(2, 3, color.RGBA{12, 23, 31, 129})
	if e := png.Encode(&img, source); e != nil {
		t.Fatal(e)
	}
	img.WriteString("sensitive")
	upload("background", img.Bytes(), "picture.png", 200)
	if len(list(current["assets"])) != 4 || obj(current["settings"])["background"] != true {
		t.Fatal(current)
	}
	data := mediaCall(t, s, "GET", route+"/asset?id="+str(font, "id"), nil, 200)
	if data.Header().Get("Content-Type") != "font/ttf" || !bytes.Equal(data.Body.Bytes(), goregular.TTF) {
		t.Fatal("font bytes changed")
	}
	mediaCall(t, s, "PUT", route, M{"revision": "", "settings": M{"theme": "dark"}}, 400)
	current = mediaResponse(
		t,
		s,
		"PUT",
		route,
		M{
			"revision": current["revision"],
			"settings": M{
				"theme":          "dark",
				"ui_font":        "asset:" + str(font, "id"),
				"compact":        true,
				"sidebar":        []string{"chat", "media", "skills"},
				"sidebar_custom": true,
				"light_accent":   "#3344ff",
			},
		},
	)
	code := mediaResponse(t, s, "GET", route+"/export?code=true", nil)
	if !strings.HasPrefix(str(code, "code"), themeCode) {
		t.Fatal(code)
	}
	exported := mediaResponse(t, s, "GET", route+"/export?assets=true&layout=true&name=demo", nil)
	if len(list(exported["assets"])) != 2 {
		t.Fatal("included unused fonts")
	}
	target := testService(t)
	view := mediaResponse(t, target, "POST", route+"/review", M{"content": code["code"]})
	if obj(view["settings"])["compact"] != false || obj(view["settings"])["ui_font"] != "default" {
		t.Fatal(view)
	}
	req := M{"content": encode(exported), "revision": "", "assets": true, "layout": true}
	view = mediaResponse(t, target, "POST", route+"/review", req)
	if len(list(view["warnings"])) > 0 {
		t.Fatal(view)
	}
	req["stamp"] = view["stamp"]
	mediaCall(t, target, "POST", route+"/import", req, 400)
	req["confirmed"] = true
	req["layout"] = false
	mediaCall(t, target, "POST", route+"/import", req, 400)
	req["layout"] = true
	imported := mediaResponse(t, target, "POST", route+"/import", req)
	if len(list(imported["assets"])) != 2 || obj(imported["settings"])["theme"] != "dark" ||
		obj(imported["settings"])["compact"] != true ||
		imported["undo"] != true {
		t.Fatal(imported)
	}
	undo := mediaResponse(t, target, "POST", route+"/undo", M{"revision": imported["revision"]})
	if len(list(undo["assets"])) != 0 || obj(undo["settings"])["theme"] != "system" || undo["undo"] == true {
		t.Fatal(undo)
	}
	remove := mediaResponse(t, s, "DELETE", route+"/asset?id="+str(font, "id")+"&revision="+str(current, "revision"), nil)
	if obj(remove["settings"])["ui_font"] != "default" {
		t.Fatal(remove)
	}
	check := mediaResponse(
		t,
		s,
		"POST",
		route+"/review",
		M{
			"revision": remove["revision"],
			"content": encode(
				M{
					"format":   "bqtrain-theme",
					"version":  2,
					"settings": M{"scale": 111, "ui_font": "unsafe('abc')", "missing": true},
				},
			),
		},
	)
	if len(list(check["warnings"])) != 3 || num(obj(check["settings"]), "scale") != 111 {
		t.Fatal(check)
	}
}

func TestAppearanceFontSource(t *testing.T) {
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "example.ttf"), goregular.TTF, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "invalid.ttf"), bytes.Repeat([]byte("bad"), 400), 0600); e != nil {
		t.Fatal(e)
	}
	if fonts := scanFontFamilies(t.Context(), []string{dir}); len(fonts) != 1 || !strings.Contains(fonts[0], "Go") {
		t.Fatal(fonts)
	}
	s := testService(t)
	r := WithClientLocation(httptest.NewRequest("POST", "/api/settings/appearance/fonts", nil), false, true)
	if _, e := s.appearanceHTTP(httptest.NewRecorder(), r, "/fonts", M{"confirmed": true}); e == nil {
		t.Fatal("remote enumeration permitted")
	}
	for _, name := range []string{"go", "gobold", "gomono"} {
		mediaCall(t, s, "GET", "/api/settings/appearance/asset?id="+name, nil, 200)
	}
}
