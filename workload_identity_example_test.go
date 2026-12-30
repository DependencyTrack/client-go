package dtrack_test

import (
	"context"
	"fmt"

	"github.com/DependencyTrack/client-go"
)

// This example demonstrates how a Kubernetes pod authenticates through workload identity federation,
// using a projected service account token instead of an API key.
func ExampleWithWorkloadIdentity() {
	client, err := dtrack.NewClient("https://dtrack.example.com",
		dtrack.WithWorkloadIdentity("k8s-prod", "bom-uploader",
			dtrack.SubjectTokenFromFile("/var/run/secrets/dependency-track/token")))
	if err != nil {
		panic(err)
	}

	// The token is exchanged for a Dependency-Track session on the first authenticated request.
	self, err := client.User.GetSelf(context.TODO())
	if err != nil {
		panic(err)
	}

	fmt.Println(self.Username)
}
