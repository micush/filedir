package cocoa

import (
	"runtime"
	"sync"
)

// AppKit belongs to the program's first thread.  Loop runs there and takes the events; everything else that touches
// AppKit is handed to it with Do or Sync.

func init() { runtime.LockOSThread() } // init runs on the first thread, and so then does main

var (
	mu       sync.Mutex
	queued   []func()
	handlers []func(event ID) bool // true: the event is dealt with and is not passed on
	after    []func()              // run on every turn of the loop
	app      ID
	fast     int // how many want the loop to turn quickly
)

// App is the application object, made at the first call, which has to be on the first thread.
func App() ID {
	if app == 0 {
		app = Msg(Class("NSApplication"), "sharedApplication")
		Msg(app, "setActivationPolicy:", 1) // an app of the menu bar: no Dock icon
		Msg(app, "finishLaunching")
	}
	return app
}

// OnMain reports whether the caller is on the first thread.
func OnMain() bool { return MsgBool(Class("NSThread"), "isMainThread") }

// Do has fn run on the first thread, soon, and does not wait.
func Do(fn func()) {
	mu.Lock()
	queued = append(queued, fn)
	mu.Unlock()
}

// Sync has fn run on the first thread and waits for it.
func Sync(fn func()) {
	runtime.LockOSThread() // so that the answer to "which thread" stays true
	defer runtime.UnlockOSThread()
	if OnMain() {
		fn()
		return
	}
	done := make(chan struct{})
	Do(func() {
		defer close(done)
		fn()
	})
	<-done
}

// Handle and Each are called on the first thread only.
func Handle(h func(ID) bool) { handlers = append(handlers, h) }

// Each has fn run on every turn of the loop.
func Each(fn func()) { after = append(after, fn) }

// Quick keeps the loop turning often while something needs it; by is 1 to ask and -1 to stop asking.
func Quick(by int) { fast += by }

// Loop takes events until stop is closed.  It is called by main.
func Loop(stop <-chan struct{}) {
	App()
	mode := Msg(String("kCFRunLoopDefaultMode"), "retain")
	for {
		select {
		case <-stop:
			return
		default:
		}
		Pool(func() {
			wait := 0.1
			if fast > 0 {
				wait = 0.02
			}
			date, _ := MsgF(Class("NSDate"), "dateWithTimeIntervalSinceNow:", nil, wait)
			for n := 0; n < 200; n++ {
				e := Msg(App(), "nextEventMatchingMask:untilDate:inMode:dequeue:", ^uintptr(0), date, mode, 1)
				if e == 0 {
					break
				}
				taken := false
				for _, h := range handlers {
					if taken = h(e); taken {
						break
					}
				}
				if !taken {
					Msg(App(), "sendEvent:", e)
				}
				date = 0 // what else is waiting, without waiting for more
			}
			mu.Lock()
			run := queued
			queued = nil
			mu.Unlock()
			for _, fn := range run {
				fn()
			}
			for _, fn := range after {
				fn()
			}
		})
	}
}
