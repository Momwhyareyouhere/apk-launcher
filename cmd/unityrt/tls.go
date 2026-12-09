package main

import (
	"encoding/pem"
	"fmt"
	"os"

	"apk-launcher/internal/hostabi"
)

// HTTPS: Unity checks server certificates against the phone's trusted
// authorities, which it asks Java for: TrustManagerFactory.getInstance(
// getDefaultAlgorithm()), init(null), getTrustManagers(), and from the
// X509TrustManager getAcceptedIssuers(), each certificate's getEncoded().
// The trusted authorities here are the PC's own (/etc/ssl/certs).

var caBundles = []string{
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/pki/tls/certs/ca-bundle.crt",
	"/etc/ssl/cert.pem",
}

func seedTLS() {
	var certs []uintptr
	for _, path := range caBundles {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for {
			var block *pem.Block
			block, data = pem.Decode(data)
			if block == nil {
				break
			}
			if block.Type != "CERTIFICATE" {
				continue
			}
			c := hostabi.NewFakeObject("java/security/cert/X509Certificate")
			hostabi.SetObjectMethodResult(c, "getEncoded", hostabi.NewByteArray(block.Bytes))
			certs = append(certs, c)
		}
		break
	}
	if len(certs) == 0 {
		fmt.Fprintln(os.Stderr, "unityrt: no system certificates found: HTTPS will fail")
	}
	const tmf = "javax/net/ssl/TrustManagerFactory"
	factory := hostabi.NewFakeObject(tmf)
	manager := hostabi.NewFakeObject("javax/net/ssl/X509TrustManager")
	issuers := hostabi.NewObjectArray(certs)
	call := hostabi.SetFakeMethodCallFunc
	call(tmf, "getDefaultAlgorithm", func(uintptr, string, [3]uintptr) uintptr { return hostabi.NewJavaString("PKIX") })
	call(tmf, "getInstance", func(uintptr, string, [3]uintptr) uintptr { return factory })
	call(tmf, "init", func(uintptr, string, [3]uintptr) uintptr { return 0 })
	call(tmf, "getTrustManagers", func(uintptr, string, [3]uintptr) uintptr {
		return hostabi.NewObjectArray([]uintptr{manager})
	})
	for _, c := range []string{"javax/net/ssl/X509TrustManager", "javax/net/ssl/TrustManager"} {
		call(c, "getAcceptedIssuers", func(uintptr, string, [3]uintptr) uintptr { return issuers })
	}

	// Network: connected, as over Wi-Fi (Unity: 2 = ReachableViaLocalAreaNetwork)
	hostabi.SetFakeMethodResult(unityPlayer, "getNetworkConnectivity", 2)
}
