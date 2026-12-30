//go:build darwin

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>
#include "darwin_app.h"

@interface StashAppDelegate : NSObject <NSApplicationDelegate, NSWindowDelegate, WKNavigationDelegate>
@property (nonatomic, strong) NSStatusItem *statusItem;
@property (nonatomic, strong) NSMenuItem *statusHeadlineItem;
@property (nonatomic, strong) NSMenuItem *statusSubtitleItem;
@property (nonatomic, strong) NSWindow *window;
@property (nonatomic, strong) WKWebView *webView;
@property (nonatomic, copy) NSString *initialURL;
@property (nonatomic, strong) NSData *trayIconData;
@property (nonatomic, strong) NSData *appIconData;
@property (nonatomic, assign) BOOL startInBackground;
@end

static StashAppDelegate *gDelegate = nil;

@implementation StashAppDelegate

- (void)applicationDidFinishLaunching:(NSNotification *)notification {
	if (self.appIconData.length > 0) {
		NSImage *appImg = [[NSImage alloc] initWithData:self.appIconData];
		if (appImg) {
			[NSApp setApplicationIconImage:appImg];
		}
	}

	[self setupMainMenu];
	[self setupStatusItem];
	[self setupWindow];

	if (!self.startInBackground) {
		[self showWindow];
	}
}

- (void)setupMainMenu {
	NSMenu *menubar = [[NSMenu alloc] init];
	NSMenuItem *appMenuItem = [[NSMenuItem alloc] init];
	[menubar addItem:appMenuItem];
	[NSApp setMainMenu:menubar];

	NSMenu *appMenu = [[NSMenu alloc] initWithTitle:@"Stash"];
	[appMenu addItemWithTitle:@"Hide Stash" action:@selector(hide:) keyEquivalent:@"h"];
	[appMenu addItem:[NSMenuItem separatorItem]];
	[appMenu addItemWithTitle:@"Quit Stash" action:@selector(terminate:) keyEquivalent:@"q"];
	[appMenuItem setSubmenu:appMenu];

	// Standard Edit menu so Cmd+C / Cmd+V / Cmd+A work inside WKWebView inputs!
	NSMenuItem *editMenuItem = [[NSMenuItem alloc] init];
	[menubar addItem:editMenuItem];
	NSMenu *editMenu = [[NSMenu alloc] initWithTitle:@"Edit"];
	[editMenu addItemWithTitle:@"Undo" action:@selector(undo:) keyEquivalent:@"z"];
	[editMenu addItemWithTitle:@"Redo" action:@selector(redo:) keyEquivalent:@"Z"];
	[editMenu addItem:[NSMenuItem separatorItem]];
	[editMenu addItemWithTitle:@"Cut" action:@selector(cut:) keyEquivalent:@"x"];
	[editMenu addItemWithTitle:@"Copy" action:@selector(copy:) keyEquivalent:@"c"];
	[editMenu addItemWithTitle:@"Paste" action:@selector(paste:) keyEquivalent:@"v"];
	[editMenu addItemWithTitle:@"Select All" action:@selector(selectAll:) keyEquivalent:@"a"];
	[editMenuItem setSubmenu:editMenu];
}

- (void)setupStatusItem {
	self.statusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
	if (self.trayIconData.length > 0) {
		NSImage *img = [[NSImage alloc] initWithData:self.trayIconData];
		if (img) {
			[img setSize:NSMakeSize(18, 18)];
			[img setTemplate:YES];
			self.statusItem.button.image = img;
		}
	} else {
		self.statusItem.button.title = @"Stash";
	}
	self.statusItem.button.toolTip = @"Stash — Mac Backup & Switch Control Center";

	NSMenu *menu = [[NSMenu alloc] initWithTitle:@"Stash"];
	menu.autoenablesItems = NO;

	self.statusHeadlineItem = [[NSMenuItem alloc] initWithTitle:@"Stash · Checking readiness..." action:nil keyEquivalent:@""];
	self.statusHeadlineItem.enabled = NO;
	[menu addItem:self.statusHeadlineItem];

	self.statusSubtitleItem = [[NSMenuItem alloc] initWithTitle:@"Loading..." action:nil keyEquivalent:@""];
	self.statusSubtitleItem.enabled = NO;
	[menu addItem:self.statusSubtitleItem];

	[menu addItem:[NSMenuItem separatorItem]];

	[self addMenuItem:menu title:@"Back Up Now (+ Git WIP)" tag:STASH_ACTION_BACKUP_NOW];
	[self addMenuItem:menu title:@"Sync to Cloud Now" tag:STASH_ACTION_SYNC_CLOUD];
	[self addMenuItem:menu title:@"Sync External Drives" tag:STASH_ACTION_SYNC_DRIVES];

	[menu addItem:[NSMenuItem separatorItem]];

	[self addMenuItem:menu title:@"Open Control Center" tag:STASH_ACTION_OPEN_OVERVIEW];
	[self addMenuItem:menu title:@"Cloud & Auto-Backup Schedule..." tag:STASH_ACTION_OPEN_CLOUD];
	[self addMenuItem:menu title:@"External Drives & StartOnMount..." tag:STASH_ACTION_OPEN_DRIVES];
	[self addMenuItem:menu title:@"Restore This Mac..." tag:STASH_ACTION_OPEN_RESTORE];

	[menu addItem:[NSMenuItem separatorItem]];

	NSMenuItem *quitItem = [[NSMenuItem alloc] initWithTitle:@"Quit Stash" action:@selector(onQuit:) keyEquivalent:@"q"];
	quitItem.target = self;
	[menu addItem:quitItem];

	self.statusItem.menu = menu;
}

- (void)addMenuItem:(NSMenu *)menu title:(NSString *)title tag:(NSInteger)tag {
	NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:title action:@selector(onMenuItem:) keyEquivalent:@""];
	item.target = self;
	item.tag = tag;
	[menu addItem:item];
}

- (void)onMenuItem:(NSMenuItem *)sender {
	stashGoMenuAction((int)sender.tag);
}

- (void)onQuit:(id)sender {
	[NSApp terminate:nil];
}

- (void)setupWindow {
	NSRect frame = NSMakeRect(0, 0, 1120, 740);
	NSWindowStyleMask style = NSWindowStyleMaskTitled | NSWindowStyleMaskClosable | NSWindowStyleMaskMiniaturizable | NSWindowStyleMaskResizable;
	self.window = [[NSWindow alloc] initWithContentRect:frame styleMask:style backing:NSBackingStoreBuffered defer:NO];
	self.window.title = @"Stash";
	self.window.minSize = NSMakeSize(860, 560);
	self.window.releasedWhenClosed = NO;
	self.window.delegate = self;
	[self.window center];

	WKWebViewConfiguration *cfg = [[WKWebViewConfiguration alloc] init];
	self.webView = [[WKWebView alloc] initWithFrame:self.window.contentView.bounds configuration:cfg];
	self.webView.autoresizingMask = NSViewWidthSizable | NSViewHeightSizable;
	self.webView.navigationDelegate = self;
	[self.window.contentView addSubview:self.webView];

	NSURL *url = [NSURL URLWithString:self.initialURL];
	if (url) {
		[self.webView loadRequest:[NSURLRequest requestWithURL:url]];
	}
}

- (void)showWindow {
	[NSApp activateIgnoringOtherApps:YES];
	[self.window makeKeyAndOrderFront:nil];
}

- (BOOL)windowShouldClose:(NSWindow *)sender {
	// Hide window so Stash keeps running quietly in the macOS menu bar.
	[sender orderOut:nil];
	return NO;
}

- (BOOL)applicationShouldHandleReopen:(NSApplication *)sender hasVisibleWindows:(BOOL)flag {
	[self showWindow];
	return YES;
}

- (void)webView:(WKWebView *)webView decidePolicyForNavigationAction:(WKNavigationAction *)navigationAction decisionHandler:(void (^)(WKNavigationActionPolicy))decisionHandler {
	NSURL *url = navigationAction.request.URL;
	if (url && ([url.host isEqualToString:@"127.0.0.1"] || [url.host isEqualToString:@"localhost"])) {
		decisionHandler(WKNavigationActionPolicyAllow);
		return;
	}
	if (url && ([url.scheme isEqualToString:@"http"] || [url.scheme isEqualToString:@"https"])) {
		[[NSWorkspace sharedWorkspace] openURL:url];
		decisionHandler(WKNavigationActionPolicyCancel);
		return;
	}
	decisionHandler(WKNavigationActionPolicyAllow);
}

@end

void stash_app_run(
	const char *initialURL,
	const void *trayIconBytes,
	size_t trayIconLen,
	const void *appIconBytes,
	size_t appIconLen,
	int startInBackground
) {
	@autoreleasepool {
		[NSApplication sharedApplication];
		[NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];

		gDelegate = [[StashAppDelegate alloc] init];
		gDelegate.initialURL = initialURL ? [NSString stringWithUTF8String:initialURL] : @"";
		if (trayIconBytes && trayIconLen > 0) {
			gDelegate.trayIconData = [NSData dataWithBytes:trayIconBytes length:trayIconLen];
		}
		if (appIconBytes && appIconLen > 0) {
			gDelegate.appIconData = [NSData dataWithBytes:appIconBytes length:appIconLen];
		}
		gDelegate.startInBackground = startInBackground != 0;

		[NSApp setDelegate:gDelegate];
		[NSApp run];
	}
}

void stash_app_update_status(const char *headline, const char *subtitle) {
	NSString *h = headline ? [NSString stringWithUTF8String:headline] : @"";
	NSString *s = subtitle ? [NSString stringWithUTF8String:subtitle] : @"";
	dispatch_async(dispatch_get_main_queue(), ^{
		if (gDelegate.statusHeadlineItem) {
			gDelegate.statusHeadlineItem.title = h;
		}
		if (gDelegate.statusSubtitleItem) {
			gDelegate.statusSubtitleItem.title = s;
		}
	});
}

void stash_app_show_tab(const char *tabName) {
	NSString *tab = tabName ? [NSString stringWithUTF8String:tabName] : @"overview";
	dispatch_async(dispatch_get_main_queue(), ^{
		if (!gDelegate) return;
		[gDelegate showWindow];
		NSString *js = [NSString stringWithFormat:@"window.stashNavigate && window.stashNavigate('%@');", tab];
		[gDelegate.webView evaluateJavaScript:js completionHandler:nil];
	});
}

void stash_app_trigger_js(const char *jsCode) {
	NSString *js = jsCode ? [NSString stringWithUTF8String:jsCode] : @"";
	dispatch_async(dispatch_get_main_queue(), ^{
		if (!gDelegate) return;
		[gDelegate showWindow];
		[gDelegate.webView evaluateJavaScript:js completionHandler:nil];
	});
}
