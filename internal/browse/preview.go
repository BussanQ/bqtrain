package browse

import (
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// Do not evaluate generated markup in the Wails view, the authenticated
// workbench origin, or the network-enabled browser. Render this document in
// the offline process only. Its child frame has an opaque security origin.
func Document(kind, source string, runtime []byte) (string, error) {
	return PreviewDocument(kind, source, runtime, false)
}
func PreviewDocument(kind, source string, runtime []byte, assets bool) (string, error) {
	if len(source) == 0 || len(source) > 2<<20 {
		return "", errors.New("预览内容需要在 1 字节到 2 MiB 之间")
	}
	head := `<!doctype html><meta charset=utf-8><meta http-equiv="Content-Security-Policy" content="default-src 'none'; script-src 'unsafe-inline'; img-src data: blob:; style-src 'unsafe-inline'; font-src data:; media-src data: blob:; connect-src 'none'; frame-src 'none'; base-uri 'none'; form-action 'none'"><style>body{font:16px system-ui;margin:0}svg{max-width:100%}pre#error{color:#af243a;white-space:pre-wrap;padding:14px}</style>`
	if assets {
		// Only network requests intercepted and fulfilled by the broker can
		// succeed. Frame navigation, connections, workers and forms stay blocked.
		for _, source := range []string{"img-src", "script-src", "style-src", "font-src", "media-src"} {
			head = strings.Replace(head, source+" ", source+" https: http: ", 1)
		}
	}
	var body string
	switch strings.ToLower(kind) {
	case "html", "svg", "htm":
		body = source
	case "js", "jsx", "tsx", "javascript", "react", "ts", "typescript":
		if len(runtime) == 0 {
			return "", errors.New("缺少本机预览运行库，请重新构建界面")
		}
		converted := api.Transform(
			source,
			api.TransformOptions{
				Loader:   api.LoaderTSX,
				Target:   api.ES2020,
				Format:   api.FormatCommonJS,
				JSX:      api.JSXTransform,
				LogLevel: api.LogLevelSilent,
			},
		)
		if len(converted.Errors) > 0 {
			first := converted.Errors[0]
			if first.Location != nil {
				return "", fmt.Errorf("第 %d 行第 %d 列：%s", first.Location.Line, first.Location.Column+1, first.Text)
			}
			return "", errors.New(first.Text)
		}
		body = `<div id="root"></div><pre hidden id="error"></pre><script>` + string(runtime) + `</script>
<script>
const show=(e)=>{console.error(e);const p=document.getElementById('error');p.hidden=false;p.textContent=String(e?.message||e)}
addEventListener('error',e=>show(e.error||e.message))
addEventListener('unhandledrejection',e=>show(e.reason))
try{
 const module={exports:{}}
 function require(name){
   if(name==='react')return window.React
   if(name==='react-dom/client'||name==='react-dom')return window.ReactDOM
   throw Error('离线预览不支持模块 '+name)
 }
 const view=(function(module,exports,require,React,ReactDOM){
` + string(converted.Code) + `
 return module.exports.default||(typeof App==='function'?App:undefined)
 })(module,module.exports,require,window.React,window.ReactDOM)
 if(view)ReactDOM.createRoot(document.getElementById('root')).render(React.isValidElement(view)?view:React.createElement(view))
}catch(e){show(e)}
</script>`
	default:
		return "", errors.New("可预览 HTML、SVG 和 JSX / TSX 代码")
	}
	if assets {
		// A renderer can preload assets before the child target is attached.
		// Publish the source only after the broker signals this frame. The
		// JSON encoder quotes all markup inside the bootstrap script.
		encoded, _ := json.Marshal(head + body)
		head = ""
		body = "<script>window.bqPreviewStart=()=>{delete window.bqPreviewStart;document.open();document.write(" + string(
			encoded,
		) + ");document.close()};console.debug('bq-preview-waiting')</script>"
	}
	return `<!doctype html><meta charset="utf-8"><title>本机作品预览</title><style>*{margin:0;border:0}iframe{width:100vw;height:100vh;display:block}</style><iframe sandbox="allow-scripts" referrerpolicy="no-referrer" srcdoc="` + html.EscapeString(
		head+body,
	) + `"></iframe>`, nil
}
