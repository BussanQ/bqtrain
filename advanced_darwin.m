#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

// This window deliberately owns an independent browsing context. External
// top-level links open in the user's browser, never in the application shell.
@interface BQWebWindow : NSObject <WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate, NSWindowDelegate>
@property(retain) NSWindow *window;
@property(retain) WKWebView *web;
@property(retain) NSURL *root;
@property(retain) NSMapTable *saves;
@end
static BQWebWindow *workspace;

@implementation BQWebWindow
- (BOOL)owns:(NSURL *)url {
    return [self.root.scheme isEqual:url.scheme] && [self.root.host isEqual:url.host]
        && (self.root.port == url.port || [self.root.port isEqual:url.port]);
}
- (void)webView:(WKWebView *)web decidePolicyForNavigationAction:(WKNavigationAction *)action decisionHandler:(void (^)(WKNavigationActionPolicy))complete {
    NSURL *url = action.request.URL;
    if (@available(macOS 11.3, *)) {
        if (action.shouldPerformDownload && [self owns:web.URL] &&
            ([self owns:url] || [url.scheme isEqual:@"blob"] || [url.scheme isEqual:@"data"])) {
            complete(WKNavigationActionPolicyDownload);
            return;
        }
    }
    if (action.targetFrame && (!action.targetFrame.mainFrame || [self owns:url])) {
        complete(WKNavigationActionPolicyAllow);
        return;
    }
    if ([self owns:url]) [self.web loadRequest:action.request];
    else if (([url.scheme isEqual:@"https"] || [url.scheme isEqual:@"http"]) &&
             action.navigationType == WKNavigationTypeLinkActivated)
        [[NSWorkspace sharedWorkspace] openURL:url];
    complete(WKNavigationActionPolicyCancel);
}
- (void)webView:(WKWebView *)web decidePolicyForNavigationResponse:(WKNavigationResponse *)n decisionHandler:(void (^)(WKNavigationResponsePolicy))complete {
    if (@available(macOS 11.3, *)) {
        if ([self owns:n.response.URL] && [n.response isKindOfClass:NSHTTPURLResponse.class]) {
            NSString *disposition = [(NSHTTPURLResponse *)n.response valueForHTTPHeaderField:@"Content-Disposition"];
            if (!n.canShowMIMEType || [disposition.lowercaseString hasPrefix:@"attachment"]) {
                complete(WKNavigationResponsePolicyDownload);
                return;
            }
        }
    }
    complete(WKNavigationResponsePolicyAllow);
}
- (void)webView:(WKWebView *)web navigationAction:(WKNavigationAction *)action didBecomeDownload:(WKDownload *)download API_AVAILABLE(macos(11.3)) {
    download.delegate = self;
}
- (void)webView:(WKWebView *)web navigationResponse:(WKNavigationResponse *)response didBecomeDownload:(WKDownload *)download API_AVAILABLE(macos(11.3)) {
    download.delegate = self;
}
- (void)download:(WKDownload *)download willPerformHTTPRedirection:(NSHTTPURLResponse *)response newRequest:(NSURLRequest *)request decisionHandler:(void (^)(WKDownloadRedirectPolicy))complete API_AVAILABLE(macos(11.3)) {
    complete([self owns:request.URL] ? WKDownloadRedirectPolicyAllow : WKDownloadRedirectPolicyCancel);
}
- (void)download:(WKDownload *)download decideDestinationUsingResponse:(NSURLResponse *)response suggestedFilename:(NSString *)name completionHandler:(void (^)(NSURL *))complete API_AVAILABLE(macos(11.3)) {
    NSWindow *window = self.window;
    if (!window) { complete(nil); return; }
    NSSavePanel *panel = [NSSavePanel savePanel];
    panel.nameFieldStringValue = name.lastPathComponent.length ? name.lastPathComponent : @"download";
    [panel beginSheetModalForWindow:window completionHandler:^(NSModalResponse result) {
        if (result != NSModalResponseOK || !panel.URL || window != self.window) { complete(nil); return; }
        // WebKit needs a non-existing destination. Keep any previous file
        // intact until the transfer completes and the user-approved save commits.
        NSError *error = nil;
        NSURL *staging = [NSFileManager.defaultManager URLForDirectory:NSItemReplacementDirectory
            inDomain:NSUserDomainMask appropriateForURL:panel.URL create:YES error:&error];
        if (!staging) { complete(nil); if(error) [NSApp presentError:error]; return; }
        NSURL *partial = [staging URLByAppendingPathComponent:@"payload"];
        if (!self.saves) self.saves = [NSMapTable strongToStrongObjectsMapTable];
        [self.saves setObject:@[partial, panel.URL] forKey:download];
        complete(partial);
    }];
}
- (void)discardSave:(WKDownload *)download API_AVAILABLE(macos(11.3)) {
    NSArray<NSURL *> *paths = [self.saves objectForKey:download];
    if (paths) [NSFileManager.defaultManager removeItemAtURL:paths[0].URLByDeletingLastPathComponent error:NULL];
    [self.saves removeObjectForKey:download];
}
- (void)downloadDidFinish:(WKDownload *)download API_AVAILABLE(macos(11.3)) {
    NSArray<NSURL *> *paths = [self.saves objectForKey:download];
    if (!paths) return;
    NSFileManager *fm = NSFileManager.defaultManager;
    NSError *error = nil;
    if ([fm fileExistsAtPath:paths[1].path])
        [fm replaceItemAtURL:paths[1] withItemAtURL:paths[0] backupItemName:nil options:0 resultingItemURL:NULL error:&error];
    else
        [fm moveItemAtURL:paths[0] toURL:paths[1] error:&error];
    [self discardSave:download];
    if (error) [NSApp presentError:error];
}
- (void)download:(WKDownload *)download didFailWithError:(NSError *)error resumeData:(NSData *)data API_AVAILABLE(macos(11.3)) {
    [self discardSave:download];
    if (error && error.code != NSURLErrorCancelled && self.window) [NSApp presentError:error];
}
- (void)webView:(WKWebView *)web didFinishNavigation:(WKNavigation *)n {
    [web.configuration.userContentController removeAllUserScripts];
}
- (void)webView:(WKWebView *)web runOpenPanelWithParameters:(WKOpenPanelParameters *)params initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(NSArray<NSURL *> *))completion {
    NSOpenPanel *p = [NSOpenPanel openPanel];
    p.allowsMultipleSelection = params.allowsMultipleSelection;
    if (@available(macOS 10.13.4, *)) p.canChooseDirectories = params.allowsDirectories;
    [p beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse result){
        completion(result == NSModalResponseOK ? p.URLs : nil);
    }];
}
- (void)webView:(WKWebView *)web runJavaScriptConfirmPanelWithMessage:(NSString *)message initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(BOOL))complete {
    NSAlert *alert = [[[NSAlert alloc] init] autorelease];
    alert.messageText = message;
    [alert addButtonWithTitle:@"继续"];
    [alert addButtonWithTitle:@"取消"];
    [alert beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse r){complete(r == NSAlertFirstButtonReturn);}];
}
- (void)webView:(WKWebView *)web runJavaScriptAlertPanelWithMessage:(NSString *)message initiatedByFrame:(WKFrameInfo *)frame completionHandler:(void (^)(void))complete {
    NSAlert *alert = [[[NSAlert alloc] init] autorelease];
    alert.messageText = message;
    [alert beginSheetModalForWindow:self.window completionHandler:^(NSModalResponse r){complete();}];
}
- (void)windowWillClose:(NSNotification *)note {
    if (@available(macOS 11.3, *)) {
        for (WKDownload *download in self.saves.keyEnumerator.allObjects) {
            download.delegate = nil;
            [download cancel:^(NSData *data) { [self discardSave:download]; }];
        }
    }
    self.web.navigationDelegate = nil;
    self.web.UIDelegate = nil;
    [self.web stopLoading];
    self.web = nil;
    self.root = nil;
    self.window.delegate = nil;
    self.window = nil;
}
@end

void BQOpen(const char *address, const char *script) {
    NSString *s = [[NSString alloc] initWithUTF8String:script];
    NSString *a = [[NSString alloc] initWithUTF8String:address];
    dispatch_async(dispatch_get_main_queue(), ^{
        NSURL *target = [NSURL URLWithString:a];
        if (!workspace) workspace = [[BQWebWindow alloc] init];
        if (workspace.window && ![workspace owns:target]) [workspace.window close];
        if (!workspace.window) {
            NSRect frame = NSMakeRect(0, 0, 1220, 800);
            NSWindowStyleMask style = NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable;
            NSWindow *w = [[[NSWindow alloc] initWithContentRect:frame styleMask:style backing:NSBackingStoreBuffered defer:NO] autorelease];
            w.releasedWhenClosed = NO;
            w.delegate = workspace;
            w.title = @"Unsloth Studio  ·  BQTrain";
            w.minSize = NSMakeSize(840,560);
            [w center];
            WKWebViewConfiguration *config = [[[WKWebViewConfiguration alloc] init] autorelease];
            config.websiteDataStore = [WKWebsiteDataStore nonPersistentDataStore];
            WKWebView *web = [[[WKWebView alloc] initWithFrame:frame configuration:config] autorelease];
            web.UIDelegate = workspace;
            web.navigationDelegate = workspace;
            web.allowsBackForwardNavigationGestures = YES;
            w.contentView = web;
            workspace.window = w;
            workspace.web = web;
            workspace.root = target;
        }
        WKUserContentController *controller = workspace.web.configuration.userContentController;
        [controller removeAllUserScripts];
        if (s.length) {
            WKUserScript *login = [[[WKUserScript alloc] initWithSource:s injectionTime:WKUserScriptInjectionTimeAtDocumentStart forMainFrameOnly:YES] autorelease];
            [controller addUserScript:login];
        }
        [workspace.web loadRequest:[NSURLRequest requestWithURL:target]];
        [workspace.window makeKeyAndOrderFront:nil];
    });
    [a release]; [s release];
}
void BQClose(void) {
    dispatch_async(dispatch_get_main_queue(), ^{[workspace.window close];});
}
void BQBadge(int count) {
    dispatch_async(dispatch_get_main_queue(), ^{
        NSApp.dockTile.badgeLabel = count > 0 ? [NSString stringWithFormat:@"%d",count] : nil;
    });
}
