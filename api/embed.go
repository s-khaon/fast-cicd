// SPDX-License-Identifier: Apache-2.0

// Package openapicontract 内嵌对外 OpenAPI 契约文件，供控制面与测试共用。
package openapicontract

import _ "embed"

// Spec 是 OpenAPI 3.1 契约原文。
//
//go:embed openapi.yaml
var Spec []byte
