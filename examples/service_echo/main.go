// Command service_echo demonstrates an external RosariaConnect service
// reading chain state and estimating fees via the Go SDK without private key access.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	rosaria "github.com/vavassxx/rosariaconnect/sdk/go"
)

func main() {
	endpoint := flag.String("endpoint", "http://127.0.0.1:19778", "Core API endpoint (http://... or unix://...)")
	token := flag.String("token", "", "optional Bearer auth token")
	flag.Parse()

	client := rosaria.NewClient(*endpoint, *token)
	info, err := client.GetNetworkInfo(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "GetNetworkInfo:", err)
		os.Exit(1)
	}
	fee, err := client.EstimateFee(context.Background(), 350)
	if err != nil {
		fmt.Fprintln(os.Stderr, "EstimateFee:", err)
		os.Exit(1)
	}
	fmt.Printf("Connected to RosariaConnect API %s (network_id=%d, height=%d, est_fee=%d)\n",
		info.APIVersion, info.NetworkID, info.TipHeight, fee)
}
