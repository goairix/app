package lifecycle

import (
	"net"
	"os"
	"strings"
	"time"
)

// ResolveAdvertiseIP 解析服务对外注册的 IP 地址：
//  1. 优先读取显式环境变量 ADVERTISE_IP 或 K8s Downward API 注入的 POD_IP（拒绝回环/未指定/链路本地/组播地址）
//  2. 其次枚举本机已启用的非回环、非链路本地 IPv4 网卡地址
//  3. 最后回退 UDP 出口探测，彻底失败时返回 127.0.0.1
func ResolveAdvertiseIP() string {
	for _, key := range []string{"ADVERTISE_IP", "POD_IP"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			if ip := net.ParseIP(v); isUsableAdvertiseIP(ip) {
				return ip.String()
			}
		}
	}

	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, addrErr := iface.Addrs()
			if addrErr != nil {
				continue
			}
			for _, addr := range addrs {
				ipNet, ok := addr.(*net.IPNet)
				if !ok || !isUsableAdvertiseIP(ipNet.IP) {
					continue
				}
				if v4 := ipNet.IP.To4(); v4 != nil {
					return v4.String()
				}
			}
		}
	}

	if conn, err := net.DialTimeout("udp", "8.8.8.8:80", time.Second); err == nil {
		defer func() { _ = conn.Close() }()
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && isUsableAdvertiseIP(addr.IP) {
			return addr.IP.String()
		}
	}
	return "127.0.0.1"
}

// ResolveEnvAdvertiseIP 仅解析显式配置的 ADVERTISE_IP / POD_IP（无有效配置时返回空串）。
func ResolveEnvAdvertiseIP() string {
	for _, key := range []string{"ADVERTISE_IP", "POD_IP"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			if ip := net.ParseIP(v); isUsableAdvertiseIP(ip) {
				return ip.String()
			}
		}
	}
	return ""
}

func isUsableAdvertiseIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return false
	}
	return true
}

// ResolveServiceVersion 解析实例版本号：优先读取环境变量 SERVICE_VERSION，否则使用默认值。
func ResolveServiceVersion(fallback string) string {
	if v := strings.TrimSpace(os.Getenv("SERVICE_VERSION")); v != "" {
		return v
	}
	return fallback
}
