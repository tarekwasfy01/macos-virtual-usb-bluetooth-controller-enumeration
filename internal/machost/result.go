// Copyright (c) 2026 Tarek Wasfy. All rights reserved.
package machost

type ProbeResult struct {
	ControllerCreated     bool   `json:"controllerCreated"`
	ProbeOnly             bool   `json:"probeOnly"`
	SerialPortsCreated    bool   `json:"serialPortsCreated"`
	RequiredEntitlement   string `json:"requiredEntitlement"`
	ErrorDomain           string `json:"errorDomain,omitempty"`
	ErrorCode             int64  `json:"errorCode,omitempty"`
	ErrorCodeName         string `json:"errorCodeName,omitempty"`
	Error                 string `json:"error,omitempty"`
	FailureReason         string `json:"failureReason,omitempty"`
	DebugDescription      string `json:"debugDescription,omitempty"`
	UnderlyingErrorDomain string `json:"underlyingErrorDomain,omitempty"`
	UnderlyingErrorCode   int64  `json:"underlyingErrorCode,omitempty"`
	UnderlyingError       string `json:"underlyingError,omitempty"`
}
