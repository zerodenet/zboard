package handler

import (
	"errors"
	"net/http"
	"strings"

	"gorm.io/gorm"
)

// NodeKernelReconcileAsyncHandler accepts the operator intent and hands the
// long-running SSH/activation/Connector verification work to the persisted
// Task/TaskItem executor. Request cancellation therefore cannot cancel an
// accepted kernel generation or cause a browser timeout to trigger rollback.
func (h *handlers) NodeKernelReconcileAsyncHandler(w http.ResponseWriter, r *http.Request) {
	claims, err := h.requireAdmin(w, r)
	if err != nil {
		return
	}
	nodeID, err := parsePathID(r.URL.Path, "/api/v1/nodes/")
	if err != nil {
		BadRequest(w, err.Error())
		return
	}
	node, err := h.loadNode(nodeID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			NotFound(w)
			return
		}
		ServerError(w, err)
		return
	}
	driver, driverErr := h.resolveKernelRuntimeDriver(node)
	if driverErr != nil {
		BadRequest(w, driverErr.Error())
		return
	}
	if blockErr := h.checkNodeMaintenanceBlocked(r.Context(), node.ID); blockErr != nil {
		writeJSON(w, http.StatusConflict, blockErr.Error(), nil)
		return
	}
	supportsNotify := driver.Policy().Capabilities().SupportsMaintenanceNotify && h.controlLinkHub().SupportsMaintenanceNotifyFresh(r.Context(), node.ID)
	if !supportsNotify {
		if err := driver.ValidateProbeTarget(r.Context(), node); err != nil {
			BadRequest(w, err.Error())
			return
		}
	}
	request, err := decodeKernelReconcileRequest(r)
	if err != nil {
		BadRequestError(w, err)
		return
	}
	request.Version = strings.TrimSpace(request.Version)
	if request.Version == "" {
		BadRequest(w, "version is required for kernel reconcile")
		return
	}

	content := operationTaskContent{
		RequestedBy:      claims.UserID,
		Actor:            claims.Email,
		KernelVersion:    request.Version,
		KernelArtifactID: request.CachedArtifactSHA256,
		AllowDowngrade:   request.AllowDowngrade,
	}
	scope := map[string]interface{}{
		"node_ids":       []uint{node.ID},
		"kernel_version": request.Version,
	}
	if request.CachedArtifactSHA256 != "" {
		targetArch := ""
		targetABI := ""
		if node.KernelState != nil {
			targetArch = node.KernelState.Architecture
			targetABI = preferredZeroPlatformABI(kernelProbe{Libc: node.KernelState.Libc})
		}
		if _, meta, cacheErr := h.verifiedReleaseCache().LoadVerifiedBySHA(request.CachedArtifactSHA256, request.Version, "linux", targetArch, targetABI); cacheErr != nil {
			BadRequest(w, cacheErr.Error())
			return
		} else {
			scope["kernel_source"] = "verified_cache"
			scope["kernel_sha256"] = meta.BinarySHA256
			scope["kernel_size"] = meta.Size
		}
	}
	task, err := h.createOperationTask(r.Context(), claims, taskTypeNodeReconcile, scope, content, "node", []uint{node.ID}, "")
	if err != nil {
		writeOperationTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, "kernel reconcile task accepted", task)
}
