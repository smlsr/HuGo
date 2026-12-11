"""Single source for names and paths of the HUGO pack. Change values here, then run make_all.py."""
import os, pathlib
PACK = "HUGO"
SLUG = "hugo"                      # <product>
PRODUCT = "Hugo"                   # header prefix: X-Hugo-Version
MODULE = os.environ.get("HUGO_MODULE", "github.com/hugo-ai/hugo")   # ASSUMPTION A-01 (freeze)
REPO = os.environ.get("HUGO_REPO", "hugo-ai/hugo")                 # ASSUMPTION A-01
REPO_BROWSE = f"https://github.com/{REPO}/blob/main"
JIRA_KEY = "HUGO"
NS = os.environ.get("HUGO_IMPORT_NS", "hugo-r1")
BASE_VERSION = "0.1.0"
GO_VERSION = "1.26.12"
DOMAIN_LOCAL = "hugo.localtest.me"
API_PREFIX = "/api/v1"
ROOT = pathlib.Path(__file__).resolve().parent.parent          # .../HUGO
TOOLS = ROOT / "tools"
# Team: one orchestrator opening as many agents as blockers allow; continuous merge (no merge windows).
PEOPLE = ["orchestrator"]
AGENTS_PER_PERSON = 18
MERGE_MODE = "continuous"
# Default seeded project used by every Verify AC
SEED = dict(org="acme", org_name="Acme Robotics", bot="atlas", owner="owner@acme.test", admin="admin@acme.test",
            member="member@acme.test", viewer="viewer@acme.test", approver="approver@acme.test",
            operator="operator@hugo.test", other_org="globex", base=f"https://{DOMAIN_LOCAL}")
# live locations seeded by bootstrap.sh (pack path -> repo-root path)
LIVE = {
    "spec/openapi": "api/openapi",
    "spec/sql": "db/migrations",
    "spec/casbin": "config/casbin",
    "testplan": "tests/plan",
    "install": "install",
    "examples": "examples",
}
def spec(p):  return f"{PACK}/spec/{p}"
def live_spec(p): return f"docs/spec/{p}"
