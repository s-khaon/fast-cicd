// SPDX-License-Identifier: Apache-2.0
// 演示用 Go 服务：仅使用标准库，构建产物为静态二进制。
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	version := os.Getenv("APP_VERSION")
	if version == "" {
		version = "dev"
	}
	greeting := os.Getenv("GREETING")
	if greeting == "" {
		greeting = "hello from fast-cicd demo-go"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"app":      "demo-go",
			"version":  version,
			"greeting": greeting,
			"path":     r.URL.Path,
		})
	})

	log.Printf("demo-go listening on :%s version=%s", port, version)
	if err := http.ListenAndServe(":"+port, mux); err != nil {
		log.Fatal(err)
	}
}
