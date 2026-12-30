package main

/*
#cgo CFLAGS: -x objective-c -Wno-unguarded-availability
#cgo LDFLAGS: -framework Foundation
#import <Foundation/Foundation.h>

static void *beginActivity(void) {
	@autoreleasepool {
		id a = [[NSProcessInfo processInfo]
			beginActivityWithOptions:(NSActivityUserInitiated | NSActivityLatencyCritical)
			reason:@"Streaming G-code to a printer"];
		return (void *)[a retain];
	}
}

static void endActivity(void *p) {
	@autoreleasepool {
		id a = (id)p;
		[[NSProcessInfo processInfo] endActivity:a];
		[a release];
	}
}
*/
import "C"

import "sync"

// keepAwake keeps macOS from slowing the app down (App Nap, when its window
// is minimized or covered) and from idle sleep until release is called.
// Napping delayed each line of a print by up to 90 ms or more, enough to
// empty the printer's move buffer.
func keepAwake() (release func()) {
	a := C.beginActivity()
	return sync.OnceFunc(func() { C.endActivity(a) })
}
