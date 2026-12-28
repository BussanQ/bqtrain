//go:build darwin && cgo
#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#import <ScreenCaptureKit/ScreenCaptureKit.h>

int bqDesktopAccess(int ask) {
    @autoreleasepool {
        if (@available(macOS 14.0,*)) {
            if (ask==1) CGRequestScreenCaptureAccess();
            if (ask==2) {
                NSDictionary *options=@{(NSString*)kAXTrustedCheckOptionPrompt:@YES};
                AXIsProcessTrustedWithOptions((CFDictionaryRef)options);
            }
            return 4 | (CGPreflightScreenCaptureAccess()?1:0) | (AXIsProcessTrusted()?2:0);
        }
        return 0;
    }
}

// Read only the visible application windows. No pixel data is included.
static NSArray *bqEligibleWindows(void) {
    NSArray *info=[(NSArray*)CGWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly|kCGWindowListExcludeDesktopElements,kCGNullWindowID) autorelease];
    NSMutableArray *items=[NSMutableArray array];
    for(NSDictionary *entry in info){
        int pid=[entry[(NSString*)kCGWindowOwnerPID] intValue];
        if (pid<1||pid==getpid()||[entry[(NSString*)kCGWindowLayer] intValue]!=0) continue;
        NSRunningApplication *app=[NSRunningApplication runningApplicationWithProcessIdentifier:pid];
        if (!app||app.activationPolicy!=NSApplicationActivationPolicyRegular||!app.bundleIdentifier.length) continue;
        CGRect b;
        if (!CGRectMakeWithDictionaryRepresentation((CFDictionaryRef)entry[(NSString*)kCGWindowBounds],&b)) continue;
        if (b.size.width<64 || b.size.height<48) continue;
        [items addObject:@{@"id":entry[(NSString*)kCGWindowNumber],@"pid":@(pid),@"app":app.bundleIdentifier,
            @"name":app.localizedName?:app.bundleIdentifier,@"title":entry[(NSString*)kCGWindowName]?:@"",
            @"x":@(lrint(b.origin.x)),@"y":@(lrint(b.origin.y)),@"width":@(lrint(b.size.width)),@"height":@(lrint(b.size.height))}];
    }
    return items;
}
char *bqWindowList(void) {
    @autoreleasepool {
        NSData *data=[NSJSONSerialization dataWithJSONObject:bqEligibleWindows() options:0 error:NULL];
        if(!data||data.length>4*1024*1024) return NULL;
        return strndup(data.bytes,data.length);
    }
}
unsigned char *bqCaptureWindow(long long wid,int pid,int *length) {
    @autoreleasepool {
        if (@available(macOS 14.0,*)) {
            if(!CGPreflightScreenCaptureAccess()) return NULL;
            NSCondition *condition=[[[NSCondition alloc] init] autorelease];
            NSMutableDictionary *answer=[NSMutableDictionary dictionary];
            void (^finish)(NSData*)=^(NSData *result) {
                [condition lock];
                if(result) answer[@"data"]=result;
                answer[@"done"]=@YES;
                [condition signal];
                [condition unlock];
            };
            [SCShareableContent getShareableContentExcludingDesktopWindows:YES onScreenWindowsOnly:YES completionHandler:^(SCShareableContent *list,NSError *err){
                @autoreleasepool {
                    for(SCWindow *win in list.windows){
                        if(win.windowID!=wid || win.owningApplication.processID!=pid || !win.isOnScreen) continue;
                        SCContentFilter *filter=[[[SCContentFilter alloc] initWithDesktopIndependentWindow:win] autorelease];
                        SCStreamConfiguration *conf=[[[SCStreamConfiguration alloc] init] autorelease];
                        double ratio=MIN(1.0,1800.0/MAX(1.0,MAX(win.frame.size.width,win.frame.size.height)));
                        conf.width=MAX(1,lrint(win.frame.size.width*ratio));
                        conf.height=MAX(1,lrint(win.frame.size.height*ratio));
                        conf.showsCursor=NO;
                        conf.ignoreShadowsSingleWindow=YES;
                        [SCScreenshotManager captureImageWithFilter:filter configuration:conf completionHandler:^(CGImageRef img,NSError *error){
                            @autoreleasepool {
                                if(!img||error){finish(nil);return;}
                                NSBitmapImageRep *bitmap=[[[NSBitmapImageRep alloc] initWithCGImage:img] autorelease];
                                finish([bitmap representationUsingType:NSBitmapImageFileTypePNG properties:@{}]);
                            }
                        }];
                        return;
                    }
                    finish(nil);
                }
            }];
            [condition lock];
            NSDate *deadline=[NSDate dateWithTimeIntervalSinceNow:8];
            while(!answer[@"done"]&&[condition waitUntilDate:deadline]){}
            NSData *data=answer[@"data"];
            unsigned char *out=NULL;
            if(data.length>0 && data.length<=64*1024*1024){
                out=malloc(data.length);
                if(out){memcpy(out,data.bytes,data.length);*length=(int)data.length;}
            }
            [condition unlock];
            return out;
        }
        return NULL;
    }
}

int bqDesktopCorner(void){
    CGEventRef probe=CGEventCreate(NULL);
    if(!probe)return 1;
    CGPoint point=CGEventGetLocation(probe);
    CFRelease(probe);
    CGDirectDisplayID display=CGMainDisplayID();
    uint32_t n=0;
    CGGetDisplaysWithPoint(point,1,&display,&n);
    CGRect b=CGDisplayBounds(display);
    return (point.x<=CGRectGetMinX(b)+3||point.x>=CGRectGetMaxX(b)-4)
        &&(point.y<=CGRectGetMinY(b)+3||point.y>=CGRectGetMaxY(b)-4);
}

static int bqPost(pid_t pid,CGEventRef ev){
    if(!ev)return 0;
    CGEventPostToPid(pid,ev);
    CFRelease(ev);
    return 1;
}

int bqControlWindow(long long wid,int pid,const char *action,int x,int y,int delta,const char *text,const char *key){
    @autoreleasepool {
        if(!AXIsProcessTrusted()||bqDesktopCorner()||pid==getpid())return 0;
        NSRunningApplication *app=[NSRunningApplication runningApplicationWithProcessIdentifier:pid];
        if(!app)return 0;
        if (!app.isActive){
            if(![app activateWithOptions:0])return 0;
            for(int i=0;i<25&&!app.isActive;i++)[NSThread sleepForTimeInterval:0.02];
        }
        NSDictionary *win=[bqEligibleWindows() firstObject];
        if(!app.isActive||[win[@"id"] longLongValue]!=wid||[win[@"pid"] intValue]!=pid||bqDesktopCorner())return 0;
        if(strcmp(action,"type")==0||strcmp(action,"key")==0){
            NSString *value=[NSString stringWithUTF8String:text];
            NSNumber *code=@{@"enter":@36,@"tab":@48,@"escape":@53,@"space":@49,@"backspace":@51,@"left":@123,
                @"right":@124,@"up":@126,@"down":@125,@"home":@115,@"end":@119,@"pageup":@116,@"pagedown":@121}[[NSString stringWithUTF8String:key]];
            BOOL typing=strcmp(action,"type")==0;
            if (!typing&&!code)return 0;
            if(typing&&value.length>2048)return 0;
            UniChar chars[2048];
            if(typing)[value getCharacters:chars range:NSMakeRange(0,value.length)];
            for(int i=0;i<2;i++){
                CGEventRef ev=CGEventCreateKeyboardEvent(NULL,typing?0:code.unsignedShortValue,i==0);
                if(!ev)return 0;
                CGEventSetFlags(ev,0);
                if(typing)CGEventKeyboardSetUnicodeString(ev,value.length,chars);
                if(!bqPost(pid,ev))return 0;
            }
            return 1;
        }
        if(x<0||y<0||x>=[win[@"width"] intValue]||y>=[win[@"height"] intValue])return 0;
        CGPoint pos=CGPointMake([win[@"x"] intValue]+x,[win[@"y"] intValue]+y);
        if(strcmp(action,"scroll")==0){
            CGEventRef scroll=CGEventCreateScrollWheelEvent(NULL,kCGScrollEventUnitLine,1,-delta);
            if(!scroll)return 0;
            CGEventSetLocation(scroll,pos);
            return bqPost(pid,scroll);
        }
        if(strcmp(action,"move")==0)return bqPost(pid,CGEventCreateMouseEvent(NULL,kCGEventMouseMoved,pos,kCGMouseButtonLeft));
        BOOL right=strcmp(action,"right_click")==0;
        int count=strcmp(action,"double_click")==0?2:1;
        for(int click=1;click<=count;click++){
            if(!app.isActive||bqDesktopCorner())return 0;
            for (int i=0;i<2;i++){
                CGEventType kind=right?(i==0?kCGEventRightMouseDown:kCGEventRightMouseUp):(i==0?kCGEventLeftMouseDown:kCGEventLeftMouseUp);
                CGEventRef ev=CGEventCreateMouseEvent(NULL,kind,pos,right?kCGMouseButtonRight:kCGMouseButtonLeft);
                if(!ev)return 0;
                CGEventSetIntegerValueField(ev,kCGMouseEventClickState,click);
                if(!bqPost(pid,ev))return 0;
            }
        }
        return 1;
    }
}
