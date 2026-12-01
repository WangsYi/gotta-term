// altdemo is a tiny alt-screen program for the terminal integration test:
// it enters the alternate screen, draws a box, and leaves on 'q'.
package main

import (
	"fmt"
	"os"
)

func main() {
	out := os.Stdout
	fmt.Fprint(out, "\x1b[?1049h\x1b[H")
	for r := 1; r <= 10; r++ {
		fmt.Fprintf(out, "\x1b[%d;10H+", r)
		for col := 11; col < 50; col++ {
			if r == 1 || r == 10 {
				fmt.Fprint(out, "-")
			} else if col == 11 {
				fmt.Fprint(out, "|")
			}
		}
		if r == 1 || r == 10 {
			fmt.Fprint(out, "+")
		} else {
			fmt.Fprintf(out, "\x1b[%d;50H|", r)
		}
	}
	fmt.Fprint(out, "\x1b[5;20HALT SCREEN - press q")
	buf := make([]byte, 1)
	for {
		if _, err := os.Stdin.Read(buf); err != nil || buf[0] == 'q' {
			break
		}
	}
	fmt.Fprint(out, "\x1b[?1049l")
}
