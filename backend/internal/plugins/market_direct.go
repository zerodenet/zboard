package plugins

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
)

func (m *Manager) publisherDetail(parent context.Context, d MarketDetail, requested string) (MarketDetail, error) {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	list, err := m.discoverPublisherReleases(ctx, d.Entry)
	if err != nil {
		if ctx.Err() != nil {
			return d, ctx.Err()
		}
		d.Notice = "无法读取开发者仓库的发行版本，请稍后重试。"
		return d, nil
	}
	// Inspection and confirmation still re-read admission and the release list.
	// Only the requested tag can supply metadata for the selected package.
	if strings.TrimSpace(requested) != "" {
		summary, err := selectMarketRelease(list, requested)
		if err != nil {
			return d, err
		}
		release, err := m.publisherRelease(ctx, d.Entry, *summary)
		if err != nil {
			if ctx.Err() != nil {
				return d, ctx.Err()
			}
			return d, errors.New("无法读取所选版本的发行信息，请稍后重试。")
		}
		if release == nil {
			return d, errors.New("所选版本不适用于当前 ZBoard 版本")
		}
		d.Releases = []MarketRelease{*release}
		return d.selectUpdate(requested)
	}

	// Scan each channel newest-first under a single budget. One slow channel
	// must not starve the others or discard candidates already verified.
	channels := [...]string{"stable", "rc", "dev"}
	var incomplete [len(channels)]bool
	resolved := make([]*MarketRelease, len(list))
	var wg sync.WaitGroup
	for index, channel := range channels {
		wg.Go(func() {
			for i, summary := range list {
				if summary.Channel != channel {
					continue
				}
				if ctx.Err() != nil {
					incomplete[index] = true
					return
				}
				release, err := m.publisherRelease(ctx, d.Entry, summary)
				if err != nil {
					incomplete[index] = true
					continue
				}
				if release == nil {
					continue
				}
				if _, err := (MarketDetail{Platform: d.Platform, Release: release}).hostArtifact(); err == nil {
					resolved[i] = release
					return
				}
			}
		})
	}
	wg.Wait()
	if parent.Err() != nil {
		return d, parent.Err()
	}
	for _, release := range resolved {
		if release != nil {
			d.Releases = append(d.Releases, *release)
		}
	}
	for i, failed := range incomplete {
		if failed {
			d.Notice += channels[i] + " 渠道部分发行信息读取失败，版本列表可能不完整。"
		}
	}
	return d.selectUpdate("")
}

// An unrecognized or incompatible manifest is not a candidate. Transport
// failures are reported separately so a partial list cannot claim freshness.
func (m *Manager) publisherRelease(ctx context.Context, entry MarketEntry, summary MarketRelease) (*MarketRelease, error) {
	raw, err := m.fetch(ctx, summary.metadata, 256<<10)
	if err != nil {
		return nil, err
	}
	release, err := parsePublisherRelease(raw, entry, summary.Version, m.host)
	if err != nil {
		return nil, nil
	}
	release.Title, release.Notes = summary.Title, summary.Notes
	release.URL, release.PublishedAt = summary.URL, summary.PublishedAt
	return release, nil
}
