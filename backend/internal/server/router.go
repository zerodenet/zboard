package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/zerodenet/zboard/backend/internal/application"
	"github.com/zerodenet/zboard/backend/internal/handler"
	"github.com/zerodenet/zboard/backend/internal/plugins"
	"github.com/zerodenet/zboard/backend/internal/security"
	"github.com/zerodenet/zboard/backend/internal/version"
	"github.com/zerodenet/zboard/backend/internal/zeroevent"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/rest"
	"gorm.io/gorm"
)

func newRoute(method, path string, fn func(http.ResponseWriter, *http.Request)) rest.Route {
	return rest.Route{Method: method, Path: path, Handler: http.HandlerFunc(fn)}
}

// RegisterRoutes binds transports and starts application services after
// application.PrepareDatabaseSchema has completed. It never changes the schema.
func RegisterRoutes(srv *rest.Server, db *gorm.DB, jwtSecret string, credentialCipher *security.CredentialCipher, zeroArtifactDir, zeroKernelContract, zeroLocalVersion string, zeroEventSpoolConfig zeroevent.Config, pluginOptions plugins.Options, fileStorageDir ...string) (func() error, error) {
	return RegisterRoutesWithProjectionSupervisor(srv, db, jwtSecret, credentialCipher, zeroArtifactDir, zeroKernelContract, zeroLocalVersion, zeroEventSpoolConfig, pluginOptions, nil, fileStorageDir...)
}

// RegisterRoutesWithProjectionSupervisor keeps optional same-host capacity
// assistance in the server composition root. All existing callers retain the
// complete single-process behavior through RegisterRoutes above.
func RegisterRoutesWithProjectionSupervisor(srv *rest.Server, db *gorm.DB, jwtSecret string, credentialCipher *security.CredentialCipher, zeroArtifactDir, zeroKernelContract, zeroLocalVersion string, zeroEventSpoolConfig zeroevent.Config, pluginOptions plugins.Options, supervisor *application.ProjectionSupervisorOptions, fileStorageDir ...string) (func() error, error) {
	var services *application.Services
	_ = runStartupPhase("application_services", func() error { services = application.New(db, jwtSecret); return nil })
	directory := ""
	if len(fileStorageDir) > 0 {
		directory = fileStorageDir[0]
	}
	services.ConfigureFileStorage(directory)
	initialized := false
	defer func() {
		if !initialized {
			services.Close()
		}
	}()
	h, err := handler.NewHandlers(services, db, jwtSecret, credentialCipher, zeroArtifactDir, zeroKernelContract, zeroLocalVersion)
	if err != nil {
		return nil, err
	}
	if err := runStartupPhase("legacy_operation_recovery", func() error { _, err := services.RecoverLegacyOperations(context.Background()); return err }); err != nil {
		return nil, err
	}
	srv.Use(h.InstallationMiddleware)
	srv.AddRoute(newRoute(http.MethodPost, "/api/v1/files", h.FileUploadHandler), rest.WithMaxBytes((5<<20)+(64<<10)), rest.WithTimeout(time.Minute))
	srv.AddRoute(newRoute(http.MethodGet, "/media/:id", h.FileGetHandler), rest.WithTimeout(time.Minute))
	srv.AddRoute(newRoute(http.MethodHead, "/media/:id", h.FileGetHandler), rest.WithTimeout(time.Minute))
	srv.AddRoute(newRoute(http.MethodGet, "/api/v1/files/:id", h.FileGetHandler), rest.WithTimeout(time.Minute))
	srv.AddRoute(newRoute(http.MethodHead, "/api/v1/files/:id", h.FileGetHandler), rest.WithTimeout(time.Minute))
	srv.AddRoute(newRoute(http.MethodPost, "/api/v1/nodes/:id/kernel/upload", h.NodeKernelUploadHandler), rest.WithMaxBytes((128<<20)+(64<<10)), rest.WithTimeout(3*time.Minute))
	srv.AddRoute(newRoute(http.MethodPost, "/api/v1/admin/protocol-endpoints/reality-probe", h.ProtocolRealityProbeHandler), rest.WithTimeout(25*time.Second))
	srv.AddRoute(newRoute(http.MethodGet, "/api/zero/control/ws", h.ZeroControlLinkWSHandler), rest.WithTimeout(0))
	srv.AddRoute(newRoute(http.MethodGet, "/api/zero/bootstrap/script", h.ZeroBootstrapScriptHandler), rest.WithTimeout(30*time.Second))
	srv.AddRoute(newRoute(http.MethodPost, "/api/zero/bootstrap/redeem", h.ZeroBootstrapRedeemHandler), rest.WithTimeout(2*time.Minute))
	srv.AddRoute(newRoute(http.MethodGet, "/api/zero/maintenance/operations/:id/plan", h.ZeroMaintenancePlanHandler), rest.WithTimeout(30*time.Second))
	srv.AddRoute(newRoute(http.MethodGet, "/api/zero/maintenance/operations/:id/artifact", h.ZeroMaintenanceArtifactHandler), rest.WithTimeout(3*time.Minute))
	srv.AddRoute(newRoute(http.MethodPost, "/api/zero/maintenance/operations/:id/report", h.ZeroMaintenanceReportHandler), rest.WithTimeout(30*time.Second))

	srv.AddRoutes([]rest.Route{
		newRoute(http.MethodDelete, "/api/v1/files/:id", h.FileDeleteHandler),
		newRoute(http.MethodGet, "/healthz", h.HealthHandler),
		newRoute(http.MethodGet, "/api/v1/navigation", h.NavigationHandler),
		newRoute(http.MethodGet, "/api/v1/admin/menus", h.AdminMenusHandler),
		newRoute(http.MethodPut, "/api/v1/admin/menus", h.AdminMenusHandler),
		newRoute(http.MethodGet, "/readyz", h.ReadyHandler),
		newRoute(http.MethodGet, "/api/v1/version", h.VersionHandler),
		newRoute(http.MethodGet, "/api/v1/setup/status", h.SetupStatusHandler),
		newRoute(http.MethodGet, "/api/v1/system/status", h.SystemStatusHandler),
		newRoute(http.MethodGet, "/api/v1/announcements", h.PublicAnnouncementsHandler),
		newRoute(http.MethodGet, "/api/v1/account/announcements", h.AccountAnnouncementsListHandler),
		newRoute(http.MethodPost, "/api/v1/account/announcements/:id/read", h.AccountAnnouncementReadHandler),
		newRoute(http.MethodPost, "/api/v1/setup/install", h.SetupInstallWithSystemPreferencesHandler),
		newRoute(http.MethodPost, "/api/v1/auth/register", h.RegisterAuthRoutes),
		newRoute(http.MethodPost, "/api/v1/auth/register/code", h.RegistrationEmailCodeHandler),
		newRoute(http.MethodPost, "/api/v1/auth/login", h.LoginHandler),
		newRoute(http.MethodGet, "/api/v1/auth/me", h.MeHandler),
		newRoute(http.MethodPost, "/api/v1/account/integrations/credentials", h.IntegrationCredentialCreateHandler),
		newRoute(http.MethodGet, "/api/v1/account/integrations/credentials", h.IntegrationCredentialListHandler),
		newRoute(http.MethodDelete, "/api/v1/account/integrations/credentials/:id", h.IntegrationCredentialRevokeHandler),
		newRoute(http.MethodGet, "/api/v1/integrations/capabilities", h.IntegrationCapabilitiesHandler),
		newRoute(http.MethodPost, "/api/v1/integrations/capabilities/:name/invoke", h.IntegrationInvokeHandler),
		newRoute(http.MethodGet, "/api/v1/auth/oidc/callback", h.ExternalAuthCallbackHandler),
		newRoute(http.MethodPost, "/api/v1/auth/oidc/finish", h.ExternalAuthFinishHandler),
		newRoute(http.MethodPost, "/api/v1/auth/oidc/registration-code", h.ExternalRegistrationCodeHandler),
		newRoute(http.MethodPost, "/api/v1/auth/oidc/password", h.ExternalPasswordSetupHandler),
		newRoute(http.MethodGet, "/api/v1/account/cleanup-status", h.AccountCleanupStatusHandler),
		newRoute(http.MethodGet, "/api/v1/account/identities/security", h.ExternalPasswordStatusHandler),
		newRoute(http.MethodPost, "/api/v1/account/security/password", h.ChangeAccountPasswordHandler),
		newRoute(http.MethodPost, "/api/v1/account/security/confirm-password", h.ConfirmAccountPasswordHandler),
		newRoute(http.MethodGet, "/api/v1/tickets", h.TicketListHandler),
		newRoute(http.MethodGet, "/api/v1/admin/tickets", h.TicketListHandler),
		newRoute(http.MethodPost, "/api/v1/tickets", h.TicketCreateHandler),
		newRoute(http.MethodGet, "/api/v1/tickets/:id", h.TicketGetHandler),
		newRoute(http.MethodGet, "/api/v1/admin/tickets/:id", h.TicketGetHandler),
		newRoute(http.MethodPost, "/api/v1/tickets/:id/messages", h.TicketReplyHandler),
		newRoute(http.MethodPost, "/api/v1/admin/tickets/:id/messages", h.TicketReplyHandler),
		newRoute(http.MethodPost, "/api/v1/tickets/:id/close", h.TicketCloseHandler),
		newRoute(http.MethodPut, "/api/v1/admin/tickets/:id/status", h.AdminTicketStatusHandler),
		newRoute(http.MethodGet, "/api/v1/admin/users", h.AdminUsersListHandler),
		newRoute(http.MethodGet, "/api/v1/admin/users/:id", h.AdminUserGetHandler),
		newRoute(http.MethodGet, "/api/v1/admin/users/:id/deletion-preview", h.AdminUserDeletionPreviewHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/users/:id", h.AdminUserDeleteHandler),
		newRoute(http.MethodPut, "/api/v1/admin/settings", h.AdminSettingsUpdateHandler),
		newRoute(http.MethodGet, "/api/v1/system/configs", h.PublicSystemConfigsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/system-configs", h.AdminSystemConfigsListHandler),
		newRoute(http.MethodPut, "/api/v1/admin/system-configs/:key", h.AdminSystemConfigUpdateHandler),
		newRoute(http.MethodGet, "/api/v1/admin/announcements", h.AdminAnnouncementsListHandler),
		newRoute(http.MethodPost, "/api/v1/admin/announcements", h.AdminAnnouncementCreateHandler),
		newRoute(http.MethodPut, "/api/v1/admin/announcements/:id", h.AdminAnnouncementUpdateHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/announcements/:id", h.AdminAnnouncementDeleteHandler),
		newRoute(http.MethodPut, "/api/v1/admin/maintenance", h.AdminMaintenanceUpdateHandler),
		newRoute(http.MethodGet, "/api/v1/admin/database-migrations/status", h.AdminDatabaseMigrationStatusHandler),
		newRoute(http.MethodPost, "/api/v1/admin/database-migrations/preflight", h.AdminDatabaseMigrationPreflightHandler),
		newRoute(http.MethodPost, "/api/v1/admin/database-migrations", h.AdminDatabaseMigrationStartHandler),
		newRoute(http.MethodPost, "/api/v1/admin/smtp/test", h.AdminSMTPTestHandler),
		newRoute(http.MethodGet, "/api/v1/admin/email-templates", h.AdminEmailTemplatesListHandler),
		newRoute(http.MethodPost, "/api/v1/admin/email-templates", h.AdminEmailTemplateCreateHandler),
		newRoute(http.MethodPost, "/api/v1/admin/email-templates/preview", h.AdminEmailTemplatePreviewHandler),
		newRoute(http.MethodPut, "/api/v1/admin/email-templates/:id", h.AdminEmailTemplateUpdateHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/email-templates/:id", h.AdminEmailTemplateDeleteHandler),
		newRoute(http.MethodGet, "/api/v1/admin/system-info", h.AdminSystemInfoHandler),
		newRoute(http.MethodGet, "/api/v1/admin/system-metrics", h.AdminSystemMetricsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/runtime-jobs", h.AdminRuntimeJobsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/runtime-jobs/registered", h.AdminRuntimeRegisteredJobsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/runtime-jobs/runs", h.AdminRuntimeHistoryHandler),
		newRoute(http.MethodGet, "/api/v1/admin/runtime-jobs/runs/:id/attempts", h.AdminRuntimeAttemptsHandler),
		newRoute(http.MethodPost, "/api/v1/admin/runtime-jobs/runs/:id/cancel", h.AdminRuntimeCancelHandler),
		newRoute(http.MethodPost, "/api/v1/admin/runtime-jobs/runs/:id/resolve", h.AdminRuntimeResolveHandler),
		newRoute(http.MethodPost, "/api/v1/admin/runtime-jobs/runs/:id/reconcile-dns", h.AdminDNSReconcileHandler),
		newRoute(http.MethodGet, "/api/v1/admin/runtime-jobs/queue", h.AdminRuntimeQueueHandler),
		newRoute(http.MethodPost, "/api/v1/admin/runtime-jobs/queue/node_publish/:id/retry", h.AdminRuntimePublicationRetryHandler),
		newRoute(http.MethodGet, "/api/v1/admin/tasks", h.AdminTasksListHandler),
		newRoute(http.MethodGet, "/api/v1/admin/tasks/summary", h.AdminTaskSummaryHandler),
		newRoute(http.MethodPost, "/api/v1/admin/tasks", h.AdminTaskCreateHandler),
		newRoute(http.MethodGet, "/api/v1/admin/tasks/:id", h.AdminTaskGetHandler),
		newRoute(http.MethodGet, "/api/v1/admin/tasks/:id/items", h.AdminTaskItemsHandler),
		newRoute(http.MethodPost, "/api/v1/admin/tasks/:id/run", h.AdminTaskRunHandler),
		newRoute(http.MethodPost, "/api/v1/admin/tasks/:id/items/:item_id/review", h.AdminMailDeliveryReviewHandler),
		newRoute(http.MethodGet, "/api/v1/admin/tasks/:id/items/:item_id/attempts", h.AdminMailDeliveryHistoryHandler),
		newRoute(http.MethodPost, "/api/v1/admin/users", h.AdminUserCreateHandler),
		newRoute(http.MethodPut, "/api/v1/admin/users/:id", h.AdminUserUpdateHandler),

		newRoute(http.MethodGet, "/api/v1/admin/node-proxy-pools", h.NodeProxyPoolsHandler),
		newRoute(http.MethodPut, "/api/v1/admin/node-proxy-pools/:id/reference", h.NodeProxyPoolReferenceHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/node-proxy-pools/:id/reference", h.NodeProxyPoolReferenceHandler),
		newRoute(http.MethodPost, "/api/v1/admin/node-proxy-pools", h.NodeProxyPoolsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/node-proxy-pools/:id/config", h.NodeProxyPoolConfigHandler),
		newRoute(http.MethodGet, "/api/v1/admin/node-proxy-pools/:id/members", h.NodeProxyPoolMembersHandler),
		newRoute(http.MethodGet, "/api/v1/admin/node-proxy-pools/:id/deletion-check", h.NodeProxyPoolDeletionCheckHandler),
		newRoute(http.MethodGet, "/api/v1/admin/node-proxy-pools/:id/runtime", h.NodeProxyPoolRuntimeHandler),
		newRoute(http.MethodPost, "/api/v1/admin/node-proxy-pools/:id/sync", h.NodeProxyPoolSyncHandler),
		newRoute(http.MethodPut, "/api/v1/admin/node-proxy-pools/:id", h.NodeProxyPoolsHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/node-proxy-pools/:id", h.NodeProxyPoolsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/port-forwards", h.PortForwardsHandler),
		newRoute(http.MethodPost, "/api/v1/admin/port-forwards", h.PortForwardsHandler),
		newRoute(http.MethodPut, "/api/v1/admin/port-forwards/:id", h.PortForwardsHandler),
		newRoute(http.MethodPatch, "/api/v1/admin/port-forwards/:id", h.PortForwardsHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/port-forwards/:id", h.PortForwardsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/network-entries", h.NetworkEntriesHandler),
		newRoute(http.MethodPost, "/api/v1/admin/network-entries", h.NetworkEntriesHandler),
		newRoute(http.MethodPost, "/api/v1/admin/network-entries/batch", h.NetworkEntryBatchCreateHandler),
		newRoute(http.MethodPut, "/api/v1/admin/network-entries/:id", h.NetworkEntriesHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/network-entries/:id", h.NetworkEntriesHandler),
		newRoute(http.MethodGet, "/api/v1/admin/node-cleanup-script", h.NodeCleanupScriptHandler),
		newRoute(http.MethodGet, "/api/v1/admin/node-install-script", h.NodeInstallScriptHandler),
		newRoute(http.MethodGet, "/api/v1/admin/node-observation-intents", h.NodeObservationIntentsHandler),
		newRoute(http.MethodPost, "/api/v1/admin/node-observation-intents/:id/retry", h.NodeObservationIntentRetryHandler),
		newRoute(http.MethodGet, "/api/v1/admin/nodes/:id/deletion-check", h.NodeDeletionCheckHandler),
		newRoute(http.MethodGet, "/api/v1/admin/nodes/:id/deletion", h.NodeRetirementHandler),
		newRoute(http.MethodPost, "/api/v1/admin/nodes/:id/deletion", h.NodeRetirementHandler),
		newRoute(http.MethodGet, "/api/v1/admin/nodes/:id/retirement", h.NodeRetirementHandler),
		newRoute(http.MethodPost, "/api/v1/admin/nodes/:id/retirement", h.NodeRetirementHandler),
		newRoute(http.MethodGet, "/api/v1/nodes", h.NodeListHandler),
		newRoute(http.MethodPost, "/api/v1/nodes", h.NodeCreateHandler),
		newRoute(http.MethodPost, "/api/v1/admin/node-operations", h.NodeBatchOperationHandler),
		newRoute(http.MethodGet, "/api/v1/admin/nodes/:id/address-candidates", h.NodeAddressCandidatesHandler),
		newRoute(http.MethodGet, "/api/v1/nodes/:id", h.NodeDetailHandler),
		newRoute(http.MethodPut, "/api/v1/nodes/:id", h.NodeUpdateHandler),
		newRoute(http.MethodDelete, "/api/v1/nodes/:id", h.NodeCascadeDeleteHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/ssh/test", h.NodeSSHTestHandler),
		newRoute(http.MethodPut, "/api/v1/nodes/:id/ssh", h.NodeSSHConfigHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/ssh/host-key/reset", h.NodeSSHHostKeyResetHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/ssh/terminal-ticket", h.NodeSSHTerminalTicketHandler),
		newRoute(http.MethodGet, "/api/v1/nodes/:id/ssh/terminal", h.NodeSSHTerminalHandler),
		newRoute(http.MethodGet, "/api/v1/nodes/:id/kernel", h.NodeKernelStateHandler),
		newRoute(http.MethodGet, "/api/v1/nodes/:id/load", h.NodeLoadHandler),
		newRoute(http.MethodGet, "/api/v1/nodes/:id/device-load", h.NodeDeviceLoadHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/traffic/reset", h.ResetNodeTrafficHandler),
		newRoute(http.MethodGet, "/api/v1/nodes/:id/system-actions", h.NodeSystemActionsHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/system-actions", h.NodeSystemActionsHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/diagnostics", h.NodeRuntimeDiagnosticsHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/diagnostics/trace-route", h.NodeTraceRouteHandler),
		newRoute(http.MethodGet, "/api/v1/nodes/:id/diagnostics/tcp-half-close/options", h.NodeTCPHalfCloseOptionsHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/diagnostics/tcp-half-close", h.NodeTCPHalfCloseProbeHandler),
		newRoute(http.MethodGet, "/api/v1/nodes/:id/flows", h.NodeFlowsHandler),
		newRoute(http.MethodGet, "/api/v1/nodes/:id/route-policy", h.NodeRoutePolicyHandler),
		newRoute(http.MethodPut, "/api/v1/nodes/:id/route-policy", h.NodeRoutePolicyHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/route-policy/preview", h.NodeRoutePolicyPreviewHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/management-connection/test", h.NodeManagementConnectionTestHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/kernel/detect", h.NodeKernelDetectHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/kernel/reconcile", h.NodeKernelReconcileAsyncHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/kernel/rollback", h.NodeKernelRollbackAsyncHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/kernel/maintenance/reconcile", h.NodeMaintenanceReconcileHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/kernel/maintenance/acknowledge-repair", h.NodeMaintenanceAcknowledgeRepairHandler),
		newRoute(http.MethodGet, "/api/v1/nodes/:id/bootstrap-token", h.NodeBootstrapTokenHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/bootstrap-token", h.NodeBootstrapTokenHandler),
		newRoute(http.MethodDelete, "/api/v1/nodes/:id/bootstrap-token", h.NodeBootstrapTokenHandler),
		newRoute(http.MethodGet, "/api/v1/admin/kernel/releases/latest", h.LatestKernelReleaseHandler),
		newRoute(http.MethodGet, "/api/v1/admin/kernel/releases", h.KernelReleasesHandler),
		newRoute(http.MethodGet, "/api/v1/admin/kernel/release-proxy", h.AdminKernelReleaseProxyHandler),
		newRoute(http.MethodPut, "/api/v1/admin/kernel/release-proxy", h.AdminKernelReleaseProxyHandler),
		newRoute(http.MethodPost, "/api/v1/admin/kernel/release-proxy/test", h.AdminKernelReleaseProxyTestHandler),
		newRoute(http.MethodGet, "/api/v1/admin/kernel/cached-artifacts", h.AdminKernelCachedArtifactsHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/connector-credential", h.NodeConnectorCredentialRotateHandler),
		newRoute(http.MethodDelete, "/api/v1/nodes/:id/connector-credential", h.NodeConnectorCredentialRevokeHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/heartbeat", h.NodeConnectorHeartbeatHandler),
		newRoute(http.MethodGet, "/api/v1/nodes/:id/commands", h.NodeConnectorCommandsHandler),
		newRoute(http.MethodPost, "/api/v1/nodes/:id/report-credential", h.NodeReportCredentialRotateHandler),
		newRoute(http.MethodDelete, "/api/v1/nodes/:id/report-credential", h.NodeReportCredentialRevokeHandler),
		newRoute(http.MethodGet, "/api/v1/admin/certificates", h.ManagedCertificateListHandler),
		newRoute(http.MethodPost, "/api/v1/admin/certificates", h.ManagedCertificateCreateHandler),
		newRoute(http.MethodGet, "/api/v1/admin/certificates/:id", h.ManagedCertificateGetHandler),
		newRoute(http.MethodPut, "/api/v1/admin/certificates/:id", h.ManagedCertificateUpdateHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/certificates/:id", h.ManagedCertificateDeleteHandler),
		newRoute(http.MethodPut, "/api/v1/admin/certificates/:id/renewal", h.ManagedCertificateRenewalUpdateHandler),
		newRoute(http.MethodPost, "/api/v1/admin/certificates/:id/issue", h.ManagedCertificateIssueHandler),
		newRoute(http.MethodPost, "/api/v1/admin/certificates/:id/renew", h.ManagedCertificateRenewHandler),
		newRoute(http.MethodGet, "/api/v1/admin/provider-definitions", h.ProviderDefinitionListHandler),
		newRoute(http.MethodGet, "/api/v1/admin/provider-accounts", h.ProviderAccountListHandler),
		newRoute(http.MethodPost, "/api/v1/admin/provider-accounts", h.ProviderAccountCreateHandler),
		newRoute(http.MethodPut, "/api/v1/admin/provider-accounts/:id", h.ProviderAccountUpdateHandler),
		newRoute(http.MethodPost, "/api/v1/admin/provider-accounts/:id/verify", h.ProviderAccountVerifyHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/provider-accounts/:id", h.ProviderAccountDeleteHandler),
		newRoute(http.MethodGet, "/api/v1/admin/dns-records", h.ManagedDNSListHandler),
		newRoute(http.MethodPost, "/api/v1/admin/dns-records", h.ManagedDNSCreateHandler),
		newRoute(http.MethodPut, "/api/v1/admin/dns-records/:id", h.ManagedDNSUpdateHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/dns-records/:id", h.ManagedDNSDeleteHandler),
		newRoute(http.MethodPost, "/api/v1/admin/dns-records/:id/sync", h.ManagedDNSSyncHandler),
		newRoute(http.MethodGet, "/api/v1/admin/protocol-endpoints", h.ProtocolEndpointListHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscription-delivery-order", h.SubscriptionDeliveryOrderHandler),
		newRoute(http.MethodPut, "/api/v1/admin/subscription-delivery-order", h.SubscriptionDeliveryOrderHandler),
		newRoute(http.MethodGet, "/api/v1/admin/protocol-endpoints/order", h.ProtocolEndpointOrderHandler),
		newRoute(http.MethodPut, "/api/v1/admin/protocol-endpoints/order", h.ProtocolEndpointOrderHandler),
		newRoute(http.MethodGet, "/api/v1/admin/protocol-endpoints/selection", h.ProtocolEndpointSelectionHandler),
		newRoute(http.MethodPost, "/api/v1/admin/protocol-deployments/batch", h.ProtocolBatchDeployHandler),
		newRoute(http.MethodPatch, "/api/v1/admin/protocol-endpoints/batch", h.ProtocolBatchActiveHandler),
		newRoute(http.MethodPost, "/api/v1/admin/protocol-endpoints", h.ProtocolEndpointCreateHandler),
		newRoute(http.MethodPost, "/api/v1/admin/protocol-endpoints/egress/parse", h.ProtocolEndpointEgressParseHandler),
		newRoute(http.MethodPost, "/api/v1/admin/protocol-endpoints/reality-keypair", h.ProtocolRealityKeyPairHandler),
		newRoute(http.MethodPost, "/api/v1/admin/protocol-endpoints/reality-template", h.ProtocolRealityTemplateHandler),
		newRoute(http.MethodGet, "/api/v1/admin/protocol-endpoints/:id", h.ProtocolEndpointDetailHandler),
		newRoute(http.MethodGet, "/api/v1/admin/protocol-endpoints/:id/usage-resets", h.ProtocolEndpointUsageResetsHandler),
		newRoute(http.MethodPost, "/api/v1/admin/protocol-endpoints/:id/usage-resets", h.ProtocolEndpointUsageResetsHandler),
		newRoute(http.MethodPut, "/api/v1/admin/protocol-endpoints/:id", h.ProtocolEndpointUpdateHandler),
		newRoute(http.MethodGet, "/api/v1/admin/network-entries/:id/deletion-check", h.NetworkEntryDeletionCheckHandler),
		newRoute(http.MethodGet, "/api/v1/admin/protocol-endpoints/:id/deletion-check", h.ProtocolEndpointDeletionCheckHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/protocol-endpoints/:id", h.ProtocolEndpointDeleteHandler),
		newRoute(http.MethodPatch, "/api/v1/admin/protocol-endpoints/:id/multiplier", h.ProtocolEndpointMultiplierHandler),
		newRoute(http.MethodPost, "/api/v1/admin/protocol-endpoints/:id/deploy", h.ProtocolEndpointDeployHandler),
		newRoute(http.MethodGet, "/api/v1/admin/protocol-deployments", h.ProtocolDeploymentListHandler),
		newRoute(http.MethodGet, "/api/v1/admin/node-groups", h.NodeGroupListHandler),
		newRoute(http.MethodPost, "/api/v1/admin/node-groups", h.NodeGroupCreateHandler),
		newRoute(http.MethodGet, "/api/v1/admin/node-groups/:id", h.NodeGroupDetailHandler),
		newRoute(http.MethodGet, "/api/v1/admin/node-groups/:id/deletion-check", h.NodeGroupDeletionCheckHandler),
		newRoute(http.MethodPut, "/api/v1/admin/node-groups/:id", h.NodeGroupUpdateHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/node-groups/:id", h.NodeGroupDeleteHandler),
		newRoute(http.MethodGet, "/api/v1/plans", h.PlanListCommerceHandler),
		newRoute(http.MethodPost, "/api/v1/plans", h.PlanCreateCommerceHandler),
		newRoute(http.MethodGet, "/api/v1/plans/:id", h.PublicPlanDetailCommerceHandler),
		newRoute(http.MethodGet, "/api/v1/plans/:id/skus", h.PublicPlanSKUListCommerceHandler),
		newRoute(http.MethodGet, "/api/v1/admin/fair-use/policy", h.AdminPlatformFairUsePolicyHandler),
		newRoute(http.MethodPut, "/api/v1/admin/fair-use/policy", h.AdminPlatformFairUsePolicyHandler),
		newRoute(http.MethodGet, "/api/v1/admin/plans/:id", h.PlanDetailHandler),
		newRoute(http.MethodGet, "/api/v1/admin/plans/:id/deletion-check", h.PlanDeletionCheckHandler),
		newRoute(http.MethodPut, "/api/v1/admin/plans/:id", h.PlanUpdateHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/plans/:id", h.PlanDeleteCommerceHandler),
		newRoute(http.MethodGet, "/api/v1/admin/plans/:id/fair-use/policy", h.AdminPlanFairUsePolicyHandler),
		newRoute(http.MethodPut, "/api/v1/admin/plans/:id/fair-use/policy", h.AdminPlanFairUsePolicyHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/plans/:id/fair-use/policy", h.AdminPlanFairUsePolicyHandler),
		newRoute(http.MethodGet, "/api/v1/admin/plans/:id/skus", h.PlanSKUListCommerceHandler),
		newRoute(http.MethodPost, "/api/v1/admin/plans/:id/skus", h.PlanSKUCreateCommerceHandler),
		newRoute(http.MethodGet, "/api/v1/admin/plan-skus/:id", h.PlanSKUGetCommerceHandler),
		newRoute(http.MethodGet, "/api/v1/admin/plan-skus/:id/deletion-check", h.PlanSKUDeletionCheckHandler),
		newRoute(http.MethodPut, "/api/v1/admin/plan-skus/:id", h.PlanSKUUpdateCommerceHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/plan-skus/:id", h.PlanSKUDeleteCommerceHandler),
		newRoute(http.MethodGet, "/api/v1/account/wallet", h.WalletHandler),
		newRoute(http.MethodPost, "/api/v1/account/wallet/topups", h.WalletTopUpHandler),
		newRoute(http.MethodGet, "/api/v1/orders", h.OrderListHandler),
		newRoute(http.MethodGet, "/api/v1/admin/orders", h.OrderListHandler),
		newRoute(http.MethodPost, "/api/v1/admin/orders", h.AdminOrderAssignHandler),
		newRoute(http.MethodPost, "/api/v1/admin/orders/preview", h.AdminOrderPreviewHandler),
		newRoute(http.MethodGet, "/api/v1/admin/orders/:id", h.AdminOrderGetHandler),
		newRoute(http.MethodPost, "/api/v1/admin/orders/:id/consumption-refunds", h.AdminOrderConsumptionRefundsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/consumption-refunds/:id", h.AdminConsumptionRefundHandler),
		newRoute(http.MethodPost, "/api/v1/admin/orders/:id/subscription-access", h.AdminOrderSubscriptionAccessHandler),
		newRoute(http.MethodGet, "/api/v1/admin/orders/:id/payment-events", h.AdminOrderPaymentEventsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/users/:id/wallet", h.AdminUserWalletHandler),
		newRoute(http.MethodPost, "/api/v1/admin/wallet-credits", h.AdminWalletCreditHandler),
		newRoute(http.MethodPost, "/api/v1/admin/wallet-debits", h.AdminWalletDirectDebitHandler),
		newRoute(http.MethodGet, "/api/v1/admin/wallet-adjustments", h.AdminWalletAdjustmentsHandler),
		newRoute(http.MethodPost, "/api/v1/admin/wallet-adjustments", h.AdminWalletAdjustmentsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/wallet-adjustments/:id", h.AdminWalletAdjustmentHandler),
		newRoute(http.MethodPost, "/api/v1/admin/wallet-adjustments/:id/payout-results", h.AdminWalletAdjustmentHandler),
		newRoute(http.MethodPost, "/api/v1/admin/wallet-adjustments/:id/reverse", h.AdminWalletAdjustmentHandler),
		newRoute(http.MethodGet, "/api/v1/admin/orders/:id/payment-receipts", h.PaymentReceiptsHandler),
		newRoute(http.MethodPost, "/api/v1/admin/orders/:id/payment-receipts/resolve", h.ResolvePaymentReceiptHandler),
		newRoute(http.MethodGet, "/api/v1/orders/:id/payment-receipts", h.PaymentReceiptsHandler),
		newRoute(http.MethodGet, "/api/v1/orders/:id/funding", h.OrderFundingHandler),
		newRoute(http.MethodPost, "/api/v1/orders/:id/funding", h.OrderFundingHandler),
		newRoute(http.MethodPost, "/api/v1/orders/:id/wallet-pay", h.WalletPayOrderHandler),
		newRoute(http.MethodPost, "/api/v1/orders", h.OrderCreateCommerceValidatedHandler),
		newRoute(http.MethodPost, "/api/v1/orders/preview", h.OrderPreviewHandler),
		newRoute(http.MethodGet, "/api/v1/commerce/discount-providers", h.CommerceDiscountProvidersHandler),
		newRoute(http.MethodPost, "/api/v1/orders/:id/pay", h.OrderPayCommerceHandler),
		newRoute(http.MethodPost, "/api/v1/admin/orders/:id/pay", h.OrderPayCommerceHandler),
		newRoute(http.MethodPost, "/api/v1/orders/:id/cancel", h.OrderCancelHandler),
		newRoute(http.MethodPost, "/api/v1/admin/orders/:id/cancel", h.OrderCancelHandler),
		newRoute(http.MethodPost, "/api/v1/orders/:id/pay-callback", h.OrderPayCallbackCommerceHandler),
		newRoute(http.MethodGet, "/api/v1/subscriptions", h.SubscriptionsHandler),
		newRoute(http.MethodGet, "/api/v1/subscriptions/:id/value", h.SubscriptionValueHandler),
		newRoute(http.MethodPost, "/api/v1/subscriptions/:id/unsubscribe", h.SubscriptionValueHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscriptions/:id/value", h.AdminSubscriptionValueHandler),
		newRoute(http.MethodPost, "/api/v1/admin/subscriptions/:id/unsubscribe", h.AdminSubscriptionValueHandler),
		newRoute(http.MethodGet, "/api/v1/subscriptions/:id/automatic-renewal", h.AutomaticRenewalHandler),
		newRoute(http.MethodPut, "/api/v1/subscriptions/:id/automatic-renewal", h.AutomaticRenewalHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscriptions", h.SubscriptionsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscriptions/:id", h.AdminSubscriptionGetHandler),
		newRoute(http.MethodPut, "/api/v1/admin/subscriptions/:id/quota", h.AdminSubscriptionQuotaHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscriptions/:id/credential-migration", h.AdminSubscriptionCredentialMigrationHandler),
		newRoute(http.MethodPost, "/api/v1/admin/subscriptions/:id/credential-migration", h.AdminSubscriptionCredentialMigrationHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/subscriptions/:id/credential-migration", h.AdminSubscriptionCredentialMigrationHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscriptions/:id/fair-use/metrics", h.AdminSubscriptionFairUseMetricsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscriptions/:id/fair-use/observations", h.AdminSubscriptionFairUseObservationsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscriptions/:id/fair-use/policy", h.AdminSubscriptionFairUsePolicyHandler),
		newRoute(http.MethodPut, "/api/v1/admin/subscriptions/:id/fair-use/policy", h.AdminSubscriptionFairUsePolicyHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/subscriptions/:id/fair-use/policy", h.AdminSubscriptionFairUsePolicyHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscriptions/:id/fair-use/state", h.AdminSubscriptionFairUseStateHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscriptions/:id/fair-use/events", h.AdminSubscriptionFairUseEventsHandler),
		newRoute(http.MethodPost, "/api/v1/admin/subscriptions/:id/fair-use/evaluate", h.AdminSubscriptionFairUseEvaluateHandler),
		newRoute(http.MethodGet, "/api/v1/account/subscriptions/:id/access", h.AccountSubscriptionAccessHandler),
		newRoute(http.MethodPost, "/api/v1/account/subscriptions/:id/access/rotate", h.AccountSubscriptionAccessRotateHandler),
		newRoute(http.MethodDelete, "/api/v1/account/subscriptions/:id/access", h.AccountSubscriptionAccessRevokeHandler),
		newRoute(http.MethodGet, "/api/v1/subscription/protocol-loads", h.AccountProtocolLoadHandler),
		newRoute(http.MethodGet, "/api/v1/client/subscription/:token", h.ScopedClientSubscriptionHandler),
		newRoute(http.MethodGet, "/api/v1/rules/:tag", h.PublicManagedRuleSetHandler),
		newRoute(http.MethodGet, "/api/v1/traffic/summary", h.TrafficSummaryHandler),
		newRoute(http.MethodGet, "/api/v1/admin/traffic/summary", h.TrafficSummaryHandler),
		newRoute(http.MethodGet, "/api/v1/traffic/records", h.TrafficUsageRecordsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/traffic/records", h.TrafficUsageRecordsHandler),
		newRoute(http.MethodGet, "/api/v1/traffic/trends", h.TrafficTrendsSystemCalendarWithPrincipalFlowReplayHandler),
		newRoute(http.MethodGet, "/api/v1/admin/traffic/user-activity", h.AdminUserTrafficActivityHandler),
		newRoute(http.MethodGet, "/api/v1/admin/traffic/trends", h.TrafficTrendsSystemCalendarWithPrincipalFlowReplayHandler),
		newRoute(http.MethodGet, "/api/v1/traffic/reconciliation", h.TrafficReconciliationHandler),
		newRoute(http.MethodGet, "/api/v1/admin/traffic/reconciliation", h.TrafficReconciliationHandler),
		newRoute(http.MethodPost, "/api/v1/traffic/report", h.TrafficReportHandler),
		newRoute(http.MethodPost, "/api/zero/events", h.ZeroEventFairUseTelemetryHandler),
		newRoute(http.MethodGet, "/api/v1/admin/dashboard", h.DashboardHandler),
		newRoute(http.MethodGet, "/api/v1/admin/dashboard/overview", h.DashboardOverviewSystemCalendarHandler),
		newRoute(http.MethodGet, "/api/v1/admin/dashboard/traffic-rankings", h.DashboardTrafficRankingsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/entity-references", h.AdminEntityReferencesHandler),
		newRoute(http.MethodGet, "/api/v1/admin/audit-logs", h.AuditLogsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/audit-logs/:id", h.AuditLogDetailHandler),
		newRoute(http.MethodGet, "/api/v1/admin/operation-logs", h.OperationLogsHandler),
		newRoute(http.MethodGet, "/api/v1/admin/operation-logs/:source/:id", h.OperationLogDetailHandler),
		newRoute(http.MethodGet, "/api/v1/subscription-templates", h.SubscriptionTemplateListHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscription-rule-sets", h.AdminSubscriptionRuleSetListHandler),
		newRoute(http.MethodPost, "/api/v1/admin/subscription-rule-sets", h.AdminSubscriptionRuleSetCreateHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscription-rule-sets/:id/content", h.AdminSubscriptionRuleSetContentHandler),
		newRoute(http.MethodPut, "/api/v1/admin/subscription-rule-sets/:id/content", h.AdminSubscriptionRuleSetContentHandler),
		newRoute(http.MethodPost, "/api/v1/admin/subscription-rule-sets/:id/import", h.AdminSubscriptionRuleSetImportHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscription-rule-sets/:id", h.AdminSubscriptionRuleSetGetHandler),
		newRoute(http.MethodPut, "/api/v1/admin/subscription-rule-sets/:id", h.AdminSubscriptionRuleSetUpdateHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/subscription-rule-sets/:id", h.AdminSubscriptionRuleSetDeleteHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscription-templates", h.AdminSubscriptionTemplateListHandler),
		newRoute(http.MethodPost, "/api/v1/admin/subscription-templates", h.AdminSubscriptionTemplateCreateHandler),
		newRoute(http.MethodPost, "/api/v1/admin/subscription-templates/preview", h.AdminSubscriptionTemplatePreviewHandler),
		newRoute(http.MethodGet, "/api/v1/admin/subscription-templates/:id", h.AdminSubscriptionTemplateGetHandler),
		newRoute(http.MethodPut, "/api/v1/admin/subscription-templates/:id", h.AdminSubscriptionTemplateUpdateHandler),
		newRoute(http.MethodDelete, "/api/v1/admin/subscription-templates/:id", h.AdminSubscriptionTemplateDeleteHandler),
		newRoute(http.MethodGet, "/api/v1/system/info", h.SystemInfoHandler),
	})
	if err := runStartupPhase("system_defaults", h.ReconcileSystemConfigDefaults); err != nil {
		return nil, err
	}
	if err := runStartupPhase("legacy_database_migration_recovery", func() error { return services.RecoverLegacyDatabaseMigrations(context.Background()) }); err != nil {
		return nil, err
	}
	if err := runStartupPhase("site_defaults", h.ReconcileSiteCustomizationDefaults); err != nil {
		return nil, err
	}
	if err := runStartupPhase("subscription_templates", h.ReconcileSubscriptionTemplateDefaults); err != nil {
		return nil, err
	}
	if err := runStartupPhase("subscription_client_templates", h.SeedSubscriptionClientTemplateDefaults); err != nil {
		return nil, err
	}
	if err := runStartupPhase("mieru_credentials", h.ReconcileMieruEndpointCredentials); err != nil {
		return nil, err
	}
	if err := runStartupPhase("subscription_access", h.ReconcileSubscriptionAccessTokens); err != nil {
		return nil, err
	}
	var closeTrafficReads func() error
	err = runStartupPhase("traffic_read_pool", func() error { var err error; closeTrafficReads, err = h.ConfigureTrafficReads(); return err })
	if err != nil {
		return nil, err
	}
	if err := runStartupPhase("zero_event_spool_recovery", func() error { return h.ConfigureZeroEventSpool(zeroEventSpoolConfig) }); err != nil {
		_ = closeTrafficReads()
		return nil, err
	}
	var pluginManager *plugins.Manager
	pluginErr := runStartupPhase("plugin_runtime", func() error {
		var err error
		pluginManager, err = plugins.NewManager(db, credentialCipher, pluginOptions, version.Version)
		return err
	})
	if pluginErr != nil {
		logx.Errorf("plugin runtime unavailable; core service remains online: %v", pluginErr)
	} else {
		pluginManager.SetIdentityTransactions(services.Identity.PluginTransactions())
	}
	h.SetPluginManager(pluginManager)
	if pluginManager != nil {
		hostServices := application.NewPluginHostServices(services, h)
		h.ConfigureNativePluginHost(hostServices)
		pluginManager.SetHostServices(hostServices)
	}
	pluginRoute := func(method, path string, fn http.HandlerFunc) rest.Route {
		return newRoute(method, path, h.PluginGuard(fn))
	}
	srv.AddRoutes([]rest.Route{
		pluginRoute(http.MethodGet, "/api/v1/admin/plugins", h.AdminPluginsHandler),
		pluginRoute(http.MethodPost, "/api/v1/admin/plugins", h.AdminPluginsHandler),
		pluginRoute(http.MethodPost, "/api/v1/admin/plugins/:id/actions/:action", h.AdminPluginActionHandler),
		pluginRoute(http.MethodGet, "/api/v1/admin/plugins/:id/config", h.AdminPluginConfigHandler),
		pluginRoute(http.MethodPut, "/api/v1/admin/plugins/:id/config", h.AdminPluginConfigHandler),
		pluginRoute(http.MethodPost, "/api/v1/admin/plugins/:id/test", h.AdminPluginTestHandler),
		pluginRoute(http.MethodGet, "/api/v1/admin/plugins/:id/operations", h.AdminPluginOperationsHandler),
		pluginRoute(http.MethodGet, "/api/v1/admin/plugins/:id/logs", h.AdminPluginLogsHandler),
		pluginRoute(http.MethodGet, "/api/v1/admin/plugins/:id/migrations", h.AdminPluginMigrationsHandler),
		pluginRoute(http.MethodGet, "/api/v1/admin/plugin-market", h.AdminPluginMarketHandler),
		pluginRoute(http.MethodGet, "/api/v1/admin/plugin-market/:id", h.AdminPluginMarketDetailHandler),
		pluginRoute(http.MethodPost, "/api/v1/admin/plugin-market/:id/inspect", h.AdminPluginMarketInspectHandler),
		pluginRoute(http.MethodPost, "/api/v1/admin/plugin-market/:id/install", h.AdminPluginMarketInstallHandler),
		pluginRoute(http.MethodPost, "/api/v1/admin/plugin-market", h.AdminPluginMarketHandler),
		pluginRoute(http.MethodGet, "/api/v1/plugin-ui/catalog", h.PluginCatalogHandler),
		pluginRoute(http.MethodGet, "/api/v1/plugin-ui/slots", h.PluginSlotCatalogHandler),
		pluginRoute(http.MethodPost, "/api/v1/plugin-ui/:id/session", h.PluginSessionHandler),
		pluginRoute(http.MethodGet, "/api/v1/plugin-ui/composition", h.PluginCompositionHandler),
		pluginRoute(http.MethodPost, "/api/v1/plugin-ui/:id/identity-start", h.PluginIdentityStartHandler),
		pluginRoute(http.MethodPost, "/api/v1/plugin-ui/:id/slot-session", h.PluginSlotSessionHandler),
		pluginRoute(http.MethodPost, "/api/v1/plugin-ui/bridge", h.PluginBridgeHandler),
		pluginRoute(http.MethodDelete, "/api/v1/plugin-ui/session", h.PluginRevokeSessionHandler),
	}, rest.WithMaxBytes(plugins.MaxPackageBytes), rest.WithTimeout(60*time.Second))
	assetPath := "/api/v1/plugin-assets/:token"
	for depth := 1; depth <= 8; depth++ {
		assetPath += fmt.Sprintf("/:part%d", depth)
		srv.AddRoute(pluginRoute(http.MethodGet, assetPath, h.PluginAssetHandler))
	}
	publicPluginPath := "/.well-known"
	for depth := 1; depth <= 6; depth++ {
		publicPluginPath += fmt.Sprintf("/:part%d", depth)
		srv.AddRoute(pluginRoute(http.MethodGet, publicPluginPath, h.PluginPublicRouteHandler), rest.WithMaxBytes(plugins.MaxPublicRouteBodyBytes), rest.WithTimeout(20*time.Second))
		srv.AddRoute(pluginRoute(http.MethodPost, publicPluginPath, h.PluginPublicRouteHandler), rest.WithMaxBytes(plugins.MaxPublicRouteBodyBytes), rest.WithTimeout(20*time.Second))
	}

	h.StartAdminTaskWorker()
	h.StartNodePublishWorker()
	h.StartTrafficResetWorker()
	h.StartDiscountRedemptionWorker()
	h.StartWalletReservationWorker()
	h.StartAutomaticRenewalWorker()
	h.StartUserCleanupWorker()
	h.StartUsageProjectionWorker()
	h.StartPrincipalStatisticsWorker()
	h.StartNodeObservationWorker()
	h.StartNodeObservationMaterialRetentionWorker()
	h.StartTrafficDiagnosticRetentionWorker()
	h.StartProxyPoolSubscriptionWorker()
	h.StartFairUseEvaluationWorker()
	h.StartCertificateRenewalWorker()
	h.StartDNSPublicObservationWorker()
	if err := services.RegisterDatabaseMigrationJobs(credentialCipher); err != nil {
		h.CloseBackgroundJobs()
		if pluginManager != nil {
			pluginManager.Close()
		}
		_ = h.CloseZeroEventSpool()
		_ = closeTrafficReads()
		return nil, err
	}
	services.StartWork()
	closeSupervisor, supervisorErr := services.StartProjectionSupervisor(supervisor)
	if supervisorErr != nil {
		// This is an optional capacity failure, not a reason to revoke business
		// authorization or prevent the complete built-in executor from running.
		logx.Errorf("local projection supervisor unavailable; single-process core continues: %v", supervisorErr)
	}
	initialized = true
	return func() error {
		var supervisorCloseErr error
		if closeSupervisor != nil {
			supervisorCloseErr = closeSupervisor()
		}
		// Leave room within the default30-second container grace period for local
		// interruption/completion fences, plugin teardown and durable file flush.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := h.Shutdown(ctx)
		if pluginManager != nil {
			pluginManager.Close()
		}
		return errors.Join(supervisorCloseErr, err, closeTrafficReads())
	}, nil
}
