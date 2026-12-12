//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -mmacosx-version-min=13.0
#cgo LDFLAGS: -framework Cocoa -mmacosx-version-min=13.0

#import <Cocoa/Cocoa.h>

// Implemented in Go (gui_export_darwin.go).
extern void fsGuiShow(void);
extern void fsGuiQuit(void);
extern void fsGuiTerminate(void);

// FSAppDelegate makes FastShare a well-behaved macOS app: it answers the
// events macOS sends (opening the app again from Finder, quitting at
// logout) and shows a menu bar icon while FastShare runs in the background.
@interface FSAppDelegate : NSObject <NSApplicationDelegate>
@property(nonatomic, strong) NSStatusItem *item;
@end

@implementation FSAppDelegate
- (void)applicationDidFinishLaunching:(NSNotification *)n {
	NSStatusItem *it = [[NSStatusBar systemStatusBar] statusItemWithLength:NSSquareStatusItemLength];
	NSImage *img = [NSImage imageWithSystemSymbolName:@"arrow.up.arrow.down.circle" accessibilityDescription:@"FastShare"];
	if (img != nil) {
		img.template = YES;
		it.button.image = img;
	} else {
		it.button.title = @"FS";
	}
	it.button.toolTip = @"FastShare";
	NSMenu *m = [[NSMenu alloc] init];
	NSMenuItem *open = [[NSMenuItem alloc] initWithTitle:@"FastShare'i aç" action:@selector(openUI:) keyEquivalent:@""];
	open.target = self;
	[m addItem:open];
	[m addItem:[NSMenuItem separatorItem]];
	NSMenuItem *quit = [[NSMenuItem alloc] initWithTitle:@"FastShare'i kapat" action:@selector(quitApp:) keyEquivalent:@""];
	quit.target = self;
	[m addItem:quit];
	it.menu = m;
	self.item = it;
}

- (void)openUI:(id)sender {
	fsGuiShow();
}

- (void)quitApp:(id)sender {
	fsGuiQuit();
}

// Double-clicking FastShare.app while it runs: open the interface.
- (BOOL)applicationShouldHandleReopen:(NSApplication *)app hasVisibleWindows:(BOOL)flag {
	fsGuiShow();
	return NO;
}

// Quit from Activity Monitor, logout or shutdown: close cleanly first.
- (NSApplicationTerminateReply)applicationShouldTerminate:(NSApplication *)app {
	fsGuiTerminate();
	return NSTerminateNow;
}
@end

static FSAppDelegate *gAppDelegate;

static void fs_gui_run(void) {
	@autoreleasepool {
		NSApplication *app = [NSApplication sharedApplication];
		[app setActivationPolicy:NSApplicationActivationPolicyAccessory];
		gAppDelegate = [[FSAppDelegate alloc] init];
		app.delegate = gAppDelegate;
	}
	[NSApp run];
}
*/
import "C"

import (
	"os"
	"runtime"
)

// The application event loop must run on the main thread.
func init() { runtime.LockOSThread() }

// runMain runs the program beside the application event loop, which keeps
// the main thread, and exits when the program returns.
func runMain(run func()) {
	go func() {
		run()
		close(gui.done)
		os.Exit(0)
	}()
	C.fs_gui_run()
}
