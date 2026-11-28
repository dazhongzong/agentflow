package main

import (
	"fmt"
	"log"
	"os"
)

func main() {
	if _, err := fmt.Fprintln(os.Stdout, "AgentFlow AF-00 启动完成"); err != nil {
		log.Fatal(err)
	}
}
