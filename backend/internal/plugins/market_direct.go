package plugins

import (
	"context"
	"strings"
	"time"

	"github.com/Masterminds/semver/v3"
)

// Resolve at most one installable release per channel plus an explicit
// selection. A higher tag may target a different host or require a newer API.
func (m *Manager) publisherDetail(ctx context.Context, d MarketDetail, requested string) (MarketDetail, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	entry := d.Entry
	list, err := m.discoverPublisherReleases(ctx, entry)
	if err != nil {
		if ctx.Err() != nil {
			return d, ctx.Err()
		}
		d.Notice = "无法读取开发者仓库的发行版本，请稍后重试。"
		return d, nil
	}
	chosen := map[string]bool{}
	requested = strings.TrimPrefix(strings.TrimSpace(requested), "v")
	var native []MarketRelease
	for _, summary := range list {
		if chosen[summary.Channel] && summary.Version != requested {
			continue
		}
		raw, e := m.fetch(ctx, summary.metadata, 256<<10)
		if e != nil {
			if ctx.Err() != nil {
				return d, ctx.Err()
			}
			d.Notice = "部分发行信息读取失败，版本列表可能不完整。"
			continue
		}
		release, e := parsePublisherRelease(raw, entry, summary.Version, m.host)
		if e != nil {
			continue
		}
		release.Title, release.Notes = summary.Title, summary.Notes
		release.URL, release.PublishedAt = summary.URL, summary.PublishedAt
		d.Release = release
		if _, e = d.hostArtifact(); e == nil {
			chosen[summary.Channel] = true
			native = append(native, *release)
		} else if requested != release.Version {
			continue
		}
		d.Releases = append(d.Releases, *release)
	}
	d.Release = nil
	if requested != "" {
		d.Release, err = selectMarketRelease(d.Releases, requested)
		if err == nil {
			if _, e := d.hostArtifact(); e != nil {
				d.Notice = "此版本没有适用于当前服务器的安装包。"
			}
		}
		return d, err
	}
	if len(native) == 0 {
		if d.Notice == "" {
			d.Notice = "暂无适用于当前宿主和平台的发行包。"
		}
		return d, nil
	}
	if d.Installed != nil && d.Installed.State != "uninstalled" {
		installed, _ := semver.StrictNewVersion(strings.TrimPrefix(d.Installed.Version, "v"))
		channel, _ := marketReleaseChannel(d.Installed.Version)
		for i := range native {
			v, _ := semver.StrictNewVersion(native[i].Version)
			if installed != nil && v.GreaterThan(installed) && (native[i].Channel == channel || native[i].Channel == "stable") {
				d.Release = &native[i]
				return d, nil
			}
		}
		if installed != nil {
			if d.Notice == "" {
				d.Notice = "当前渠道暂无兼容更新，可手动选择其他发行版本。"
			}
			for i := range native {
				if native[i].Version == installed.String() {
					d.Release = &native[i]
				}
			}
			return d, nil
		}
	}
	d.Release, err = selectMarketRelease(native, "")
	return d, err
}
