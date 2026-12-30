//go:build !unix

package httpapi

import (
	"log"
	"os"
)

func clusterExecSelf() {
	log.Printf("[cluster] non-Unix platform detected; exiting so supervisor can restart HubCenter")
	os.Exit(0)
}
