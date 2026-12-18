// Decodes a captured device hello frame with the real host parser so the
// touch/key/sound_available fields are checked by the same code the desktop app
// uses, not by a regex in the Python harness.
//
// Usage: go run ./build/hello_decode "<one json line>"
package main

import (
	"fmt"
	"os"

	"github.com/RapidAI/CodeClaw/buddy/protocol"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: hello_decode <json-line>")
		os.Exit(2)
	}
	msg, err := protocol.DecodeLine([]byte(os.Args[1]))
	if err != nil {
		fmt.Println("decode error:", err)
		os.Exit(1)
	}
	fmt.Printf("type=%s proto=%d fw=%s board=%s\n", msg.Type, msg.Proto, msg.FW, msg.Board)
	fmt.Printf("touch=%v key=%v sound_available=%v asset_mode=%s\n",
		msg.Touch, msg.Key, msg.SoundAvailable, msg.AssetMode)
	if msg.Display != nil {
		fmt.Printf("disp=%dx%d round=%v panel=%s font=%s\n",
			msg.Display.Width, msg.Display.Height, msg.Display.Round, msg.Display.Panel, msg.Display.Font)
	}
}
