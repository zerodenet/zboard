package handler

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	anytlsMaxIdleSessionDurationSecs = 86_400 * 365
	anytlsMaxMinIdleSession          = 4096
)

func validateAnyTLSConfigs(server, client map[string]interface{}, managedCertificateID uint) error {
	fields := make(map[string]string)

	// 1. Server TLS certificate requirement (Zero AnyTLS inbound requires TLS).
	tlsRaw, hasTLS := server["tls"]
	var tlsObj map[string]interface{}
	if hasTLS && tlsRaw != nil {
		var ok bool
		tlsObj, ok = tlsRaw.(map[string]interface{})
		if !ok {
			fields["config"] = "服务端配置的 tls 必须是 JSON 对象。"
		}
	}
	if fields["config"] == "" {
		certPath, certPathOK := optionalTrimmedStringField(tlsObj, "cert_path")
		keyPath, keyPathOK := optionalTrimmedStringField(tlsObj, "key_path")
		if !certPathOK || !keyPathOK {
			fields["config"] = "服务端 tls.cert_path 和 tls.key_path 必须是字符串。"
		} else if managedCertificateID == 0 {
			if tlsObj == nil || certPath == "" || keyPath == "" {
				fields["config"] = "AnyTLS 入站需要 TLS 证书：未选择托管证书时，必须在服务端 tls 中同时填写 cert_path 和 key_path，或改为选择托管证书。"
			}
		} else if (certPath == "") != (keyPath == "") {
			fields["config"] = "手动证书文件路径（tls.cert_path）与私钥文件路径（tls.key_path）必须同时填写或同时留空。"
		}
	}

	// 2. Server-only padding_scheme must live on server config and follow Zero's contract.
	if fields["config"] == "" {
		if rawPadding, exists := server["padding_scheme"]; exists && rawPadding != nil {
			if err := validateAnyTLSPaddingScheme(rawPadding); err != nil {
				fields["config"] = err.Error()
			}
		}
	}
	if fields["config"] == "" {
		for _, clientOnlyKey := range []string{
			"idle_session_check_interval_secs",
			"idle_session_timeout_secs",
			"min_idle_session",
		} {
			if v, exists := server[clientOnlyKey]; exists && v != nil {
				fields["config"] = fmt.Sprintf("%s 属于客户端空闲会话参数，请填写在客户端配置中。", clientOnlyKey)
				break
			}
		}
	}

	// 3. Reject server-only fields in client config so they are never leaked into subscriptions.
	if rawPadding, exists := client["padding_scheme"]; exists && rawPadding != nil {
		fields["client_config"] = "padding_scheme 仅作用于服务端，不能写入客户端配置。"
	}
	if fields["client_config"] == "" {
		if clientTLS, ok := client["tls"].(map[string]interface{}); ok && clientTLS != nil {
			if v, exists := clientTLS["cert_path"]; exists && v != nil {
				fields["client_config"] = "服务端证书路径（cert_path）不能写入客户端配置。"
			} else if v, exists := clientTLS["key_path"]; exists && v != nil {
				fields["client_config"] = "服务端私钥路径（key_path）不能写入客户端配置。"
			}
		}
	}

	// 4. Client idle session tuning parameters (optional; omitted uses kernel defaults).
	if fields["client_config"] == "" {
		if raw, exists := client["idle_session_check_interval_secs"]; exists && raw != nil {
			val, ok := jsonStrictUint64(raw)
			if !ok || val == 0 || val > anytlsMaxIdleSessionDurationSecs {
				fields["client_config"] = "idle_session_check_interval_secs 必须是 1 至 31536000 之间的整数（单位：秒）。"
			}
		}
	}
	if fields["client_config"] == "" {
		if raw, exists := client["idle_session_timeout_secs"]; exists && raw != nil {
			val, ok := jsonStrictUint64(raw)
			if !ok || val == 0 || val > anytlsMaxIdleSessionDurationSecs {
				fields["client_config"] = "idle_session_timeout_secs 必须是 1 至 31536000 之间的整数（单位：秒）。"
			}
		}
	}
	if fields["client_config"] == "" {
		if raw, exists := client["min_idle_session"]; exists && raw != nil {
			val, ok := jsonStrictUint64(raw)
			if !ok || val > anytlsMaxMinIdleSession {
				fields["client_config"] = "min_idle_session 必须是 0 至 4096 之间的整数。"
			}
		}
	}

	if len(fields) > 0 {
		return validationError("协议配置校验失败。", fields)
	}
	return nil
}

func optionalTrimmedStringField(obj map[string]interface{}, key string) (string, bool) {
	if obj == nil {
		return "", true
	}
	raw, exists := obj[key]
	if !exists || raw == nil {
		return "", true
	}
	str, ok := raw.(string)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(str), true
}

func jsonStrictUint64(raw interface{}) (uint64, bool) {
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v != math.Trunc(v) || v > float64(math.MaxUint64) {
			return 0, false
		}
		return uint64(v), true
	case int:
		if v < 0 {
			return 0, false
		}
		return uint64(v), true
	case int64:
		if v < 0 {
			return 0, false
		}
		return uint64(v), true
	case uint64:
		return v, true
	default:
		return 0, false
	}
}

func validateAnyTLSPaddingScheme(raw interface{}) error {
	list, ok := raw.([]interface{})
	if !ok || len(list) == 0 {
		return fmt.Errorf("padding_scheme 必须是非空字符串数组（例如 [\"stop=8\", \"0=30-30\"]）。")
	}
	hasStop := false
	for i, item := range list {
		line, ok := item.(string)
		if !ok {
			return fmt.Errorf("padding_scheme 第 %d 项必须是字符串。", i+1)
		}
		if strings.ContainsAny(line, "\r\n") {
			return fmt.Errorf("padding_scheme 第 %d 行不能包含换行符。", i+1)
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			return fmt.Errorf("padding_scheme 第 %d 行必须为 key=value 格式。", i+1)
		}
		if key == "stop" {
			if hasStop {
				return fmt.Errorf("padding_scheme 不能重复定义 stop 规则。")
			}
			if _, err := strconv.ParseUint(value, 10, 32); err != nil {
				return fmt.Errorf("padding_scheme 的 stop 值必须是非负整数。")
			}
			hasStop = true
			continue
		}
		pkt, err := strconv.ParseUint(key, 10, 32)
		if err != nil {
			return fmt.Errorf("padding_scheme 第 %d 行的键必须是 stop 或非负整数。", i+1)
		}
		if value == "" {
			return fmt.Errorf("padding_scheme 第 %d 行的值不能为空。", i+1)
		}
		for idx, token := range strings.Split(value, ",") {
			if token == "c" {
				if pkt == 0 && idx == 0 {
					return fmt.Errorf("padding_scheme 的第 0 包规则不能以 c 开头。")
				}
				continue
			}
			minStr, maxStr, hasDash := strings.Cut(token, "-")
			if !hasDash || strings.Contains(maxStr, "-") {
				return fmt.Errorf("padding_scheme 第 %d 行的片段 %q 必须为 min-max 或 c。", i+1, token)
			}
			minVal, e1 := strconv.ParseInt(minStr, 10, 64)
			maxVal, e2 := strconv.ParseInt(maxStr, 10, 64)
			if e1 != nil || e2 != nil || minVal <= 0 || maxVal <= 0 {
				return fmt.Errorf("padding_scheme 第 %d 行的范围 %q 必须为正整数。", i+1, token)
			}
		}
	}
	if !hasStop {
		return fmt.Errorf("padding_scheme 必须包含一条 stop=<N> 规则。")
	}
	return nil
}
