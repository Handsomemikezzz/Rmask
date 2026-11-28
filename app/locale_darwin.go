//go:build darwin

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Foundation
#import <Foundation/Foundation.h>
#include <stdlib.h>

// rm_preferred_language returns the user's first preferred language
// ("zh-Hans-CN", "en-US"…), whatever languages the app bundle declares.
static char *rm_preferred_language(void) {
	@autoreleasepool {
		NSString *l = [[NSLocale preferredLanguages] firstObject];
		if (l == nil) return NULL;
		return strdup([l UTF8String]);
	}
}
*/
import "C"

import "unsafe"

func preferredLanguage() string {
	p := C.rm_preferred_language()
	if p == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(p))
	return C.GoString(p)
}
