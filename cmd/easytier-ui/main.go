// Command easytier-ui is the thin entrypoint that calls the applet package so
// the controller can also be reused as a multi-call applet in zteplus-box.
package main

import "zteplus-plugin-easytier/applet"

func main() {
	applet.Main()
}
