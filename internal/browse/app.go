package browse

import (
	"encoding/json"
	"errors"
	"strings"
)

// The app only runs in an opaque sandbox in a private offline Chromium
// process. The trusted parent deals with postMessage. It can queue one
// proposal for the Go host, but it cannot execute it.
func AppDocument(source string, initial M) (string, error) {
	doc, err := Document("html", source, nil)
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(initial)
	if err != nil || len(data) > 512<<10 {
		return "", errors.New("应用输入或结果过大")
	}
	const begin = `<script>(()=>{"use strict";
 const boot=`
	const end = `;
 let proposal=null;
 let ready=false;
 const send=message=>document.querySelector('iframe')?.contentWindow?.postMessage({jsonrpc:'2.0',...message},'*');
 const fail=(id,message,code=-32601)=>send({id,error:{code,message}});
 window.bqExchange=(reply)=>{
   if(reply && proposal && reply.id===proposal.id){
      proposal=null;
      send(reply)
   }
   return proposal
 };
 addEventListener("message",ev=>{
   const frame=document.querySelector('iframe');
   if(!frame || ev.source!==frame.contentWindow || ev.origin!=='null')return;
   const msg=ev.data;
   if(!msg||msg.jsonrpc!=="2.0"||typeof msg.method!=="string")return;
   const {id,method,params}=msg;
   if(method==="ui/notifications/initialized" && ready){
     if(boot.input)send({method:"ui/notifications/tool-input",params:{arguments:boot.input}});
     if(boot.output)send({method:"ui/notifications/tool-result",params:boot.output});
     return;
   }
   if(!Number.isSafeInteger(id)&&!(typeof id==="string"&&id.length<256))return;
   if(method==="ui/initialize"){
     ready=true;
     send({id,result:{protocolVersion:"2026-01-26",hostInfo:{name:"BQTrain",version:"0.4"},
        hostCapabilities:{serverTools:{},openLinks:{}},hostContext:{theme:boot.theme,locale:"zh-CN",displayMode:"inline",platform:"desktop",toolInfo:boot.info,containerDimensions:{width:innerWidth,height:innerHeight}}}});
     return
   }
   if(method==="ping"){send({id,result:{}});return}
   if(!ready||!['tools/call','ui/open-link'].includes(method))return fail(id,'Unsupported method');
   if(proposal)return fail(id,'Another request awaits confirmation',-32000);
   try{
     const data=JSON.stringify({method,id,params});
     if(data.length>65536)throw Error();
     proposal=JSON.parse(data)
   }catch{return fail(id,'Invalid request',-32602)}
 })
})();</script>`
	return strings.Replace(doc, "<iframe ", begin+string(data)+end+"<iframe ", 1), nil
}
