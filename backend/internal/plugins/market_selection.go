package plugins

import (
	"errors"
	"net/url"
	"strings"

	"github.com/Masterminds/semver/v3"
)

func requestedMarketVersion(fallback, requested string) string {
	if strings.TrimSpace(requested) == "" {
		return strings.TrimPrefix(fallback, "v")
	}
	return strings.TrimPrefix(strings.TrimSpace(requested), "v")
}

func marketReleaseChannel(version string) (string, error) {
	value, err := semver.StrictNewVersion(strings.TrimPrefix(version, "v"))
	if err != nil {
		return "", errors.New("invalid market release version")
	}
	pre := strings.ToLower(value.Prerelease())
	switch {
	case pre == "":
		return "stable", nil
	case marketPrereleaseMatches(pre, "rc"):
		return "rc", nil
	case marketPrereleaseMatches(pre, "dev"):
		return "dev", nil
	default:
		return "", errors.New("unsupported market release channel")
	}
}

func marketPrereleaseMatches(prerelease, channel string) bool {
	if prerelease == channel || strings.HasPrefix(prerelease, channel+".") {
		return true
	}
	suffix := strings.TrimPrefix(prerelease, channel)
	return suffix != prerelease && suffix != "" && suffix[0] >= '0' && suffix[0] <= '9'
}

func selectMarketRelease(releases []MarketRelease, requested string) (*MarketRelease, error) {
	version := strings.TrimPrefix(strings.TrimSpace(requested), "v")
	if version == "" {
		for _, channel := range []string{"stable", "rc", "dev"} {
			for i := range releases {
				if releases[i].Channel == channel {
					selected := releases[i]
					return &selected, nil
				}
			}
		}
		return nil, errors.New("plugin has no selectable release")
	}
	if _, err := marketReleaseChannel(version); err != nil {
		return nil, err
	}
	for i := range releases {
		if releases[i].Version == version {
			selected := releases[i]
			return &selected, nil
		}
	}
	return nil, errors.New("selected plugin version is not published")
}

func validPackagePlatform(platform string) bool {
	switch platform {
	case "any", "linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64", "windows-amd64", "windows-arm64":
		return true
	}
	return false
}

func (detail MarketDetail) hostArtifact() (MarketArtifact, error) {
	if detail.Release != nil {
		for _, artifact := range detail.Release.Artifacts {
			if artifact.Platform == detail.Platform && artifact.Size <= MaxPackageBytes {
				return artifact, nil
			}
		}
		for _, artifact := range detail.Release.Artifacts {
			_, arch, _ := strings.Cut(detail.Platform, "-")
			if artifact.Platform == "any-"+arch && artifact.Size <= MaxPackageBytes {
				return artifact, nil
			}
		}
		for _, artifact := range detail.Release.Artifacts {
			if artifact.Platform == "any" && artifact.Size <= MaxPackageBytes {
				return artifact, nil
			}
		}
	}
	return MarketArtifact{}, errors.New("当前版本没有可用于此服务器的安装包（单包上限 32 MiB）")
}

func safeMarketArtifactPath(raw, prefix string) bool {
	if !strings.HasPrefix(raw, prefix) {
		return false
	}
	name, err := url.PathUnescape(strings.TrimPrefix(raw, prefix))
	return err == nil && name != "" && !strings.ContainsAny(name, "/\\\x00") && !strings.Contains(name, "..") && strings.HasSuffix(name, ".zbplugin")
}

// Both sources return newest-first lists. Never default to a downgrade or
// change prerelease tracks when the installed version disappears from a feed.
func (d MarketDetail) selectUpdate(requested string) (MarketDetail, error) {
	installed := d.Installed != nil && d.Installed.State != "uninstalled"
	var current *semver.Version
	if installed {
		current, _ = semver.StrictNewVersion(strings.TrimPrefix(d.Installed.Version, "v"))
	}
	if strings.TrimSpace(requested) != "" {
		release, err := selectMarketRelease(d.Releases, requested)
		if err != nil {
			return d, err
		}
		d.Release = release
		if _, err := d.hostArtifact(); err != nil {
			d.Notice += "此版本没有适用于当前服务器的安装包，或超过 32 MiB 安装上限。你仍可下载发行包。"
		}
		if v, err := semver.StrictNewVersion(release.Version); err == nil && current != nil && v.LessThan(current) {
			d.Notice += "所选版本低于本地已安装版本，请确认是否需要降级。"
		}
		return d, nil
	}
	var native []MarketRelease
	for i := range d.Releases {
		candidate := &d.Releases[i]
		if _, err := (MarketDetail{Platform: d.Platform, Release: candidate}).hostArtifact(); err == nil {
			native = append(native, *candidate)
		}
	}
	if len(native) == 0 {
		if len(d.Releases) > 0 && !installed {
			d.Release, _ = selectMarketRelease(d.Releases, "")
		}
		if d.Notice == "" || len(d.Releases) > 0 {
			d.Notice += "暂无适用于当前宿主和平台的发行包。"
		}
		return d, nil
	}
	if !installed {
		var err error
		d.Release, err = selectMarketRelease(native, "")
		return d, err
	}
	if current == nil {
		d.Notice += "无法识别已安装版本，请手动选择发行版本。"
		return d, nil
	}
	channel, _ := marketReleaseChannel(d.Installed.Version)
	for i := range native {
		candidate := &native[i]
		v, err := semver.StrictNewVersion(candidate.Version)
		if err != nil {
			continue
		}
		if v.GreaterThan(current) && (candidate.Channel == channel || candidate.Channel == "stable") {
			d.Release = candidate
			return d, nil
		}
		if candidate.Version == current.String() {
			d.Release = candidate
		}
	}
	if d.Notice == "" {
		d.Notice = "当前渠道暂无兼容更新，可手动选择其他发行版本。"
	}
	return d, nil
}
