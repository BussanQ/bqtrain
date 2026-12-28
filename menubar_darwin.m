#import <Cocoa/Cocoa.h>

extern void BQMenuAction(int tag);

@interface BQMenu : NSObject <NSMenuDelegate>
@property(retain) NSStatusItem *item;
@property(retain) NSMenuItem *heading;
@property(retain) NSTimer *timer;
@end

static BQMenu *tray;
static NSArray<NSString *> *labels;
void BQMenuLabels(const char *json) {
    NSData *data = [[NSData alloc] initWithBytes:json length:strlen(json)];
    dispatch_async(dispatch_get_main_queue(), ^{
        NSArray *next = [NSJSONSerialization JSONObjectWithData:data options:0 error:NULL];
        if (![next isKindOfClass:[NSArray class]] || next.count != 10) return;
        [labels release];
        labels = [next copy];
        for (NSMenuItem *item in tray.item.menu.itemArray) {
            if (item.tag > 0 && item.tag < labels.count) item.title = labels[item.tag];
        }
    });
    [data release];
}

@implementation BQMenu
- (void)add:(NSString *)title tag:(int)tag {
    if (tag > 0 && tag < labels.count) title = labels[tag];
    NSMenuItem *entry = [self.item.menu addItemWithTitle:title action:@selector(select:) keyEquivalent:@""];
    entry.target = self;
    entry.tag = tag;
}
- (void)show {
    if (self.item) return;
    self.item = [NSStatusBar.systemStatusBar statusItemWithLength:NSSquareStatusItemLength];
    NSStatusBarButton *button = self.item.button;
    if (@available(macOS 11, *)) {
        NSImage *icon = [NSImage imageWithSystemSymbolName:@"square.stack.3d.up.fill" accessibilityDescription:@"BQTrain"];
        icon.template = YES;
        button.image = icon;
    }
    if (!button.image) button.title = @"BQ";
    button.toolTip = @"BQTrain";
    self.item.menu = [[[NSMenu alloc] initWithTitle:@"BQTrain"] autorelease];
    self.item.menu.delegate = self;
    self.heading = [self.item.menu addItemWithTitle:@"BQTrain" action:nil keyEquivalent:@""];
    [self.item.menu addItem:[NSMenuItem separatorItem]];
    [self add:@"显示工作台" tag:1];
    [self add:@"新建对话" tag:2];
    [self add:@"模型库" tag:3];
    [self add:@"训练进度" tag:4];
    [self add:@"系统监控" tag:5];
    [self.item.menu addItem:[NSMenuItem separatorItem]];
    [self add:@"运行环境" tag:6];
    [self add:@"设置…" tag:7];
    [self add:@"转入后台" tag:9];
    [self add:@"退出 BQTrain" tag:8];
    BQMenuAction(0);
}
- (void)hide {
    [self.timer invalidate];
    self.timer = nil;
    self.item.menu.delegate = nil;
    if (self.item) [NSStatusBar.systemStatusBar removeStatusItem:self.item];
    self.item = nil;
    self.heading = nil;
}
- (void)menuWillOpen:(NSMenu *)menu {
    BQMenuAction(0);
    [self.timer invalidate];
    self.timer = [NSTimer timerWithTimeInterval:3 repeats:YES block:^(NSTimer *timer){ BQMenuAction(0); }];
    [NSRunLoop.mainRunLoop addTimer:self.timer forMode:NSRunLoopCommonModes];
}
- (void)menuDidClose:(NSMenu *)menu {
    [self.timer invalidate];
    self.timer = nil;
}
- (void)select:(NSMenuItem *)sender {
    if (sender.tag == 9) {
        [NSApp hide:nil];
        return;
    }
    [NSApp unhide:nil];
    [NSApp activateIgnoringOtherApps:YES];
    BQMenuAction((int)sender.tag);
}
@end

void BQMenuEnabled(int value) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (value) {
            if (!tray) tray = [[BQMenu alloc] init];
            [tray show];
        } else {
            [tray hide];
            [tray release];
            tray = nil;
        }
    });
}

void BQMenuTitle(const char *title) {
    NSString *text = [[NSString alloc] initWithUTF8String:title];
    dispatch_async(dispatch_get_main_queue(), ^{
        NSString *label = [@"BQTrain · " stringByAppendingString:text];
        tray.heading.title = label;
        tray.item.button.toolTip = label;
    });
    [text release];
}

void BQCloseKeyWindow(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        NSWindow *window = NSApp.keyWindow;
        if (window && !window.sheetParent && !window.attachedSheet && !NSApp.modalWindow) {
            [window performClose:nil];
        }
    });
}

void BQBadge(int count) {
    dispatch_async(dispatch_get_main_queue(), ^{
        NSApp.dockTile.badgeLabel = count > 0 ? [NSString stringWithFormat:@"%d",count] : nil;
    });
}

static BOOL BQDockHidden = NO;
static id BQDidHide, BQWillUnhide;

static void BQSyncDock(BOOL hidden) {
    NSApplicationActivationPolicy policy = (BQDockHidden && hidden && tray.item)
        ? NSApplicationActivationPolicyAccessory : NSApplicationActivationPolicyRegular;
    if ([NSApp activationPolicy] != policy) [NSApp setActivationPolicy:policy];
}

void BQDockVisibility(int value) {
    dispatch_async(dispatch_get_main_queue(), ^{
        BQDockHidden = value != 0;
        NSNotificationCenter *center = NSNotificationCenter.defaultCenter;
        if (!BQDidHide) {
            BQDidHide = [center addObserverForName:NSApplicationDidHideNotification object:NSApp queue:NSOperationQueue.mainQueue usingBlock:^(NSNotification *note) {
                BQSyncDock(YES);
            }];
            BQWillUnhide = [center addObserverForName:NSApplicationWillUnhideNotification object:NSApp queue:NSOperationQueue.mainQueue usingBlock:^(NSNotification *note) {
                BQSyncDock(NO);
            }];
        }
        BQSyncDock(NSApp.isHidden);
    });
}
int BQCopyPNG(const void *data, size_t count) {
    __block int ok = 0;
    void (^write)(void) = ^{
        @autoreleasepool {
            NSData *image = [NSData dataWithBytes:data length:count];
            NSPasteboard *board = [NSPasteboard generalPasteboard];
            [board clearContents];
            ok = [board setData:image forType:NSPasteboardTypePNG] ? 1 : 0;
        }
    };
    if ([NSThread isMainThread]) write();
    else dispatch_sync(dispatch_get_main_queue(), write);
    return ok;
}
