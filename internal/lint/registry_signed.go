package lint

import (
	"os"
	"path/filepath"

	"github.com/devkit-infra/devkit/internal/registry"
	"github.com/devkit-infra/devkit/internal/workspace"
)

// registrySignedRule: idl/devkit.yaml 和它指向的 Redis 键登记表是授权（谁拥有哪些键、表、事件），由持有私钥的项目所有者签名
// （devkit registry sign → idl/registry.sig），这里用编译进 devkit 的公钥验签。别人改了登记表、或改了没重新签名，
// 每个服务的 lint 都报这一条；它不能用 devkit.yaml 的 disable 关掉（那个文件本身就在签名范围里）。
const registrySignedRule = "registry-signed"

func checkRegistrySigned(idlDir string) []Finding {
	_, sigErr := os.Stat(filepath.Join(idlDir, registry.SigFile))
	if sigErr != nil {
		// When there is no signature file yet, only require one if devkit.yaml
		// actually declares ownership / grant / disable rules (not when it only
		// carries a shared `project:` block or style thresholds).
		if r, err := workspace.LoadProjectRules(idlDir); err == nil && !r.Lint.HasGrants() {
			return nil
		}
	}
	if err := registry.Verify(idlDir, registry.TeamPublicKey()); err != nil {
		return []Finding{{"idl/" + registry.SigFile, 0, registrySignedRule,
			err.Error() + "。登记表由持有签名私钥的项目所有者维护：把要改的行交由项目所有者确认并执行 `devkit registry sign` 后一起提交；不要只改 devkit.yaml / redis-keys.txt 不重新签名"}}
	}
	return nil
}
