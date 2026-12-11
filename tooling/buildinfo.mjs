#!/usr/bin/env node
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync, realpathSync, writeFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const MODULE = "github.com/hugo-ai/hugo";

const GIT_LOCAL_ENV_VARS = [
  "GIT_DIR",
  "GIT_WORK_TREE",
  "GIT_INDEX_FILE",
  "GIT_OBJECT_DIRECTORY",
  "GIT_ALTERNATE_OBJECT_DIRECTORIES",
  "GIT_COMMON_DIR",
];

class UsageError extends Error {}

function gitOut(root, args, env = process.env) {
  if (!existsSync(resolve(root, ".git"))) {
    return "";
  }
  const childEnv = { ...process.env, ...env };
  for (const key of GIT_LOCAL_ENV_VARS) {
    delete childEnv[key];
  }
  try {
    return execFileSync("git", ["-C", root, ...args], {
      encoding: "utf8",
      env: childEnv,
      stdio: ["ignore", "pipe", "ignore"],
    }).trim();
  } catch {
    return "";
  }
}

export function resolveBuildInfo(env = process.env) {
  const root = env.BUILDINFO_ROOT || resolve(dirname(fileURLToPath(import.meta.url)), "..");
  const versionFile = resolve(root, "VERSION");
  let rawVersion;
  try {
    rawVersion = readFileSync(versionFile, "utf8");
  } catch (err) {
    if (err && typeof err === "object" && "code" in err && err.code === "ENOENT") {
      throw new Error(`VERSION file not found: ${versionFile}`);
    }
    throw err;
  }
  const baseVersion = rawVersion.replace(/\s+/g, "");
  if (!baseVersion) {
    throw new Error(`VERSION file is empty: ${versionFile}`);
  }
  const build = env.BUILD_NUMBER || env.GITHUB_RUN_NUMBER || gitOut(root, ["rev-list", "--count", "HEAD"], env) || "0";
  const commit = (
    env.RELEASE_SHA ||
    env.COMMIT_HASH ||
    env.GITHUB_SHA ||
    gitOut(root, ["rev-parse", "HEAD"], env) ||
    "unknown"
  ).toLowerCase();
  const shortHash = commit === "unknown" ? "dev" : commit.slice(0, 9);
  const buildDate = env.BUILD_DATE || new Date().toISOString().replace(/\.\d{3}Z$/, "Z");
  return {
    version: `${baseVersion}.${build}.${shortHash}`,
    baseVersion,
    build,
    commit,
    shortHash,
    buildDate,
  };
}

export function render(info, mode, file) {
  switch (mode) {
    case "--version":
      return `${info.version}\n`;
    case "--ldflags": {
      const pkg = `${MODULE}/internal/buildinfo`;
      return `-X ${pkg}.Version=${info.version} -X ${pkg}.BaseVersion=${info.baseVersion} -X ${pkg}.BuildNumber=${info.build} -X ${pkg}.CommitHash=${info.commit} -X ${pkg}.BuildDate=${info.buildDate}`;
    }
    case "--env":
      return `VERSION=${info.version}\nBASE_VERSION=${info.baseVersion}\nBUILD_NUMBER=${info.build}\nCOMMIT_HASH=${info.commit}\nBUILD_DATE=${info.buildDate}\n`;
    case "--json":
      return `${JSON.stringify(info)}\n`;
    case "--python":
      if (!file) throw new UsageError("usage: buildinfo.mjs --python FILE");
      writeFileSync(
        file,
        `VERSION = "${info.version}"\nBASE_VERSION = "${info.baseVersion}"\nBUILD_NUMBER = "${info.build}"\nCOMMIT_HASH = "${info.commit}"\nBUILD_DATE = "${info.buildDate}"\n`,
      );
      return "";
    default:
      throw new UsageError("usage: buildinfo.mjs [--version|--ldflags|--env|--json|--python FILE]");
  }
}

function isMain() {
  if (!process.argv[1]) return false;
  const selfPath = fileURLToPath(import.meta.url);
  const argPath = resolve(process.argv[1]);
  if (argPath === selfPath) return true;
  try {
    return realpathSync(argPath) === realpathSync(selfPath);
  } catch {
    return false;
  }
}

if (isMain()) {
  try {
    process.stdout.write(render(resolveBuildInfo(), process.argv[2] || "--version", process.argv[3]));
  } catch (err) {
    process.stderr.write(`${err.message}\n`);
    process.exit(err instanceof UsageError ? 2 : 1);
  }
}
