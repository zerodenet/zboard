import { describe, expect, it } from 'vitest'
import {
  normalizeMacAddress,
  validateControlLinkConnectOptions,
  validatePrincipalMatcher,
  validateServerTlsMtlsOptions,
  validateSpiffeTrustDomain,
  validateZeroRouteCondition,
} from './zeroRoutePolicy'

describe('zeroRoutePolicy contract validators', () => {
  it('normalizes MAC addresses with colon or dash separators and rejects invalid values', () => {
    expect(normalizeMacAddress('AA:BB:CC:DD:EE:FF')).toBe('aa:bb:cc:dd:ee:ff')
    expect(normalizeMacAddress('11-22-33-44-55-66')).toBe('11:22:33:44:55:66')
    expect(normalizeMacAddress('aa:bb-cc:dd:ee:ff')).toBeNull()
    expect(normalizeMacAddress('zz:bb:cc:dd:ee:ff')).toBeNull()
    expect(normalizeMacAddress('aa:bb:cc:dd:ee')).toBeNull()
  })

  it('validates SPIFFE trust domains and principal segment-boundary wildcards', () => {
    expect(validateSpiffeTrustDomain('prod.internal')).toBeNull()
    expect(validateSpiffeTrustDomain('spiffe://prod.internal')).toBeTruthy()
    expect(validateSpiffeTrustDomain('prod/internal')).toBeTruthy()

    expect(validatePrincipalMatcher('spiffe://prod.internal/ns/payments/*')).toBeNull()
    expect(validatePrincipalMatcher('spiffe://prod.internal/ns/payments/sa/gw')).toBeNull()
    expect(validatePrincipalMatcher('spiffe://prod.internal/ns/payments*')).toBeTruthy()
    expect(validatePrincipalMatcher('spiffe://prod.internal/*/sa/gw')).toBeTruthy()
  })

  it('validates api.control.connect options', () => {
    expect(validateControlLinkConnectOptions({ auto_subscribe_events: ['unknown.event'] })).toBeTruthy()
    expect(validateControlLinkConnectOptions({ auto_subscribe_events: ['flow.started', 'flow.started'] })).toBeTruthy()
    expect(validateControlLinkConnectOptions({ auto_subscribe_events: ['stats.device_load_sampled', 'flow.routed'] })).toBeNull()
    expect(validateControlLinkConnectOptions({
      connect_timeout_ms: 15000,
      announce_health_on_connect: true,
      auto_subscribe_events: ['config.changed', 'flow.completed'],
    })).toBeNull()
    expect(validateControlLinkConnectOptions({
      connect_timeout_ms: 15000,
      auto_subscribe_events: [],
    })).toBeNull()
    expect(validateControlLinkConnectOptions({ connect_timeout_ms: 0 })).toBeTruthy()
    expect(validateControlLinkConnectOptions({ connect_timeout_ms: -5 })).toBeTruthy()
  })

  it('validates ServerTlsOptionsConfig mTLS and CRL constraints', () => {
    expect(validateServerTlsMtlsOptions({
      require_client_cert: true,
      client_ca_paths: ['/etc/zero/ca.pem'],
      client_crl_paths: ['/etc/zero/revoked.crl.pem'],
      allowed_spiffe_trust_domains: ['prod.internal'],
      allowed_client_sans: ['spiffe://prod.internal/ns/pay/sa/api'],
      reload_interval_secs: 60,
    })).toBeNull()

    expect(validateServerTlsMtlsOptions({
      require_client_cert: false,
      client_ca_paths: [],
      client_crl_paths: ['/etc/zero/revoked.crl.pem'],
      allowed_spiffe_trust_domains: [],
      allowed_client_sans: [],
      reload_interval_secs: 60,
    })).toBeTruthy()

    expect(validateServerTlsMtlsOptions({
      require_client_cert: true,
      client_ca_paths: ['/etc/zero/ca.pem'],
      client_crl_paths: [],
      allowed_spiffe_trust_domains: ['spiffe://bad.domain'],
      allowed_client_sans: [],
    })).toBeTruthy()
  })

  it('validates all new route conditions and enforces dns.dispatch restrictions', () => {
    expect(validateZeroRouteCondition({ type: 'principal', values: ['spiffe://prod.internal/ns/payments/*'] })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'spiffe_trust_domain', values: ['prod.internal'] })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'source_mac', values: ['aa:bb:cc:dd:ee:ff', '11-22-33-44-55-66'] })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'process_name', values: ['curl'] })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'process_path', values: ['/usr/bin/curl'] })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'process_path_regex', values: ['^/usr/bin/.*'] })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'process_uid', values: [0, 1000] })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'domain_exact', values: ['api.example.com'] })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'ip_version', values: [4, 6] })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'ip_version', values: [4, 5] })).toBeTruthy()
    expect(validateZeroRouteCondition({ type: 'ip_version', value: 4 })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'ip_version', value: 6 })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'ip_is_private', value: true })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'source_ip_is_private', value: true })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'source_geoip', values: ['cn'] })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'asn', values: [13335] })).toBeNull()

    expect(validateZeroRouteCondition({ type: 'ip_version', value: 5 })).toBeTruthy()
    expect(validateZeroRouteCondition({ type: 'asn', values: [0] })).toBeTruthy()

    const cidrOnly = new Set(['cn-ip'])
    expect(validateZeroRouteCondition({ type: 'domain_exact', values: ['api.example.com'] }, { dnsDispatch: true, cidrOnlyRuleSets: cidrOnly })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'rule_set', tag: 'cn-domains' }, { nodePolicy: true })).toBeTruthy()
    expect(validateZeroRouteCondition({ type: 'rule_set', tag: 'cn-domains' }, { dnsDispatch: true, cidrOnlyRuleSets: cidrOnly })).toBeNull()
    expect(validateZeroRouteCondition({ type: 'rule_set', tag: 'cn-ip' }, { dnsDispatch: true, cidrOnlyRuleSets: cidrOnly })).toBeTruthy()
    expect(validateZeroRouteCondition({ type: 'source_mac', values: ['aa:bb:cc:dd:ee:ff'] }, { dnsDispatch: true, cidrOnlyRuleSets: cidrOnly })).toBeTruthy()
    expect(validateZeroRouteCondition({ type: 'principal', values: ['spiffe://prod.internal/ns/a/*'] }, { dnsDispatch: true, cidrOnlyRuleSets: cidrOnly })).toBeTruthy()
  })
})
