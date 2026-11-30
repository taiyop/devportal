import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";

const DEFAULT_REPO = "taiyop/devportal";
const RELEASES_DIR = resolve(process.cwd(), "docs", "releases");

const SEMVER_RE = /^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?(?:\+[0-9A-Za-z.-]+)?$/i;

function normalizeVersion(tagOrVersion) {
  return String(tagOrVersion ?? "")
    .trim()
    .replace(/^[vV]/, "");
}

function parseSemver(tag) {
  const match = SEMVER_RE.exec(String(tag ?? "").trim());
  if (!match) return null;
  return {
    tag: String(tag).trim(),
    major: Number(match[1]),
    minor: Number(match[2]),
    patch: Number(match[3]),
    prerelease: match[4] ? match[4].split(".") : [],
  };
}

function compareIdentifiers(a, b) {
  const aNum = /^\d+$/.test(a);
  const bNum = /^\d+$/.test(b);
  if (aNum && bNum) return Number(a) - Number(b);
  if (aNum) return -1;
  if (bNum) return 1;
  return a.localeCompare(b);
}

function compareSemver(a, b) {
  if (a.major !== b.major) return a.major - b.major;
  if (a.minor !== b.minor) return a.minor - b.minor;
  if (a.patch !== b.patch) return a.patch - b.patch;
  const aPre = a.prerelease;
  const bPre = b.prerelease;
  if (aPre.length === 0 && bPre.length === 0) return 0;
  if (aPre.length === 0) return 1;
  if (bPre.length === 0) return -1;
  const len = Math.max(aPre.length, bPre.length);
  for (let i = 0; i < len; i++) {
    if (i >= aPre.length) return -1;
    if (i >= bPre.length) return 1;
    const diff = compareIdentifiers(aPre[i], bPre[i]);
    if (diff !== 0) return diff;
  }
  return 0;
}

function git(args, { allowFailure = false } = {}) {
  try {
    return execFileSync("git", args, {
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
    }).trim();
  } catch (err) {
    if (allowFailure) return "";
    throw err;
  }
}

function detectRepo() {
  if (process.env.GITHUB_REPOSITORY) return process.env.GITHUB_REPOSITORY;
  const remote = git(["remote", "get-url", "origin"], { allowFailure: true });
  const match = remote.match(/github\.com[:/]([^/]+\/[^/]+?)(?:\.git)?$/);
  return match ? match[1] : DEFAULT_REPO;
}

function refExists(ref) {
  return git(["rev-parse", "--verify", "--quiet", `${ref}^{commit}`], { allowFailure: true }) !== "";
}

function findPreviousTag(targetTag) {
  const rawTags = git(["tag", "--list"], { allowFailure: true });
  if (!rawTags) return null;

  const targetParsed = parseSemver(targetTag);
  const targetIsPrerelease = targetParsed
    ? targetParsed.prerelease.length > 0
    : normalizeVersion(targetTag).includes("-");

  const parsedTags = rawTags
    .split("\n")
    .map((line) => line.trim())
    .filter(Boolean)
    .map(parseSemver)
    .filter(Boolean);

  if (targetParsed) {
    const candidates = parsedTags.filter((candidate) => {
      if (candidate.tag === targetTag) return false;
      if (compareSemver(candidate, targetParsed) >= 0) return false;
      if (!targetIsPrerelease && candidate.prerelease.length > 0) return false;
      return true;
    });
    candidates.sort(compareSemver);
    return candidates.length > 0 ? candidates[candidates.length - 1].tag : null;
  }

  const byDate = git(["tag", "--sort=-creatordate"], { allowFailure: true })
    .split("\n")
    .map((line) => line.trim())
    .filter((tag) => tag && tag !== targetTag);
  return byDate[0] ?? null;
}

function collectCommits(prevTag, targetRef) {
  const range = prevTag ? `${prevTag}..${targetRef}` : targetRef;
  const output = git(["log", "--no-merges", "--format=%h%x1f%s", range], { allowFailure: true });
  if (!output) return [];
  return output
    .split("\n")
    .filter(Boolean)
    .map((line) => {
      const [hash, subject = ""] = line.split("\x1f");
      return { hash, subject: subject.trim() };
    });
}

function categorizeCommits(commits) {
  const groups = {
    feat: [],
    fix: [],
    improve: [],
    docs: [],
    other: [],
  };

  for (const commit of commits) {
    const match = /^([a-z]+)(?:\(([^)]+)\))?(!)?:\s*(.+)$/i.exec(commit.subject);
    if (!match) {
      groups.other.push({ ...commit, label: commit.subject });
      continue;
    }
    const type = match[1].toLowerCase();
    const scope = match[2];
    const desc = match[4];
    const label = scope ? `**${scope}**: ${desc}` : desc;
    const item = { ...commit, label };

    if (type === "feat") groups.feat.push(item);
    else if (type === "fix") groups.fix.push(item);
    else if (type === "perf" || type === "refactor") groups.improve.push(item);
    else if (type === "docs") groups.docs.push(item);
    else groups.other.push(item);
  }

  return groups;
}

function formatCommitSection(title, items) {
  if (items.length === 0) return "";
  const bullets = items.map((item) => `- ${item.label} (\`${item.hash}\`)`).join("\n");
  return `### ${title}\n${bullets}\n`;
}

function buildFallbackNotes({ tag, version, prevTag, repo, commits }) {
  const groups = categorizeCommits(commits);
  const sections = [
    formatCommitSection("Features / 新機能", groups.feat),
    formatCommitSection("Bug Fixes / 修正", groups.fix),
    formatCommitSection("Improvements / 改善", groups.improve),
    formatCommitSection("Documentation / ドキュメント", groups.docs),
    formatCommitSection("Other Changes / その他の変更", groups.other),
  ].filter(Boolean);

  const lines = [
    `> このリリースノートは \`docs/releases/${version}.md\` が未作成のため、コミット履歴から自動生成されました。`,
    `> Auto-generated from git history because \`docs/releases/${version}.md\` was not found.`,
    "",
  ];

  if (sections.length > 0) {
    lines.push(sections.join("\n").trimEnd());
  } else {
    lines.push("- コミット差分はありません / No commit changes recorded.");
  }

  if (prevTag) {
    lines.push("", "---", "", `**Full Changelog**: https://github.com/${repo}/compare/${prevTag}...${tag}`);
  }

  return `${lines.join("\n").trimEnd()}\n`;
}

function findNotesFile(version, tag) {
  const candidates = [join(RELEASES_DIR, `${version}.md`)];
  if (tag && tag !== version) {
    candidates.push(join(RELEASES_DIR, `${tag}.md`));
  }
  for (const file of candidates) {
    if (existsSync(file)) {
      const content = readFileSync(file, "utf8").trim();
      if (content.length > 0) return { path: file, content };
    }
  }
  return null;
}

function resolveNotes(args) {
  const tag = args.tag || process.env.GITHUB_REF_NAME;
  if (!tag) {
    throw new Error("Missing --tag (or GITHUB_REF_NAME)");
  }
  const version = normalizeVersion(tag);
  const repo = args.repo || detectRepo();
  const prevTag = findPreviousTag(tag);

  const existing = findNotesFile(version, tag);
  let output;
  if (existing) {
    output = existing.content;
    if (prevTag && !/Full Changelog/i.test(output)) {
      output += `\n\n---\n\n**Full Changelog**: https://github.com/${repo}/compare/${prevTag}...${tag}`;
    }
    output = `${output.trimEnd()}\n`;
    console.error(`Using release notes file: ${existing.path}`);
  } else {
    const targetRef = refExists(tag) ? tag : "HEAD";
    const commits = collectCommits(prevTag, targetRef);
    output = buildFallbackNotes({ tag, version, prevTag, repo, commits });
    console.error(
      `No release notes file found for ${version}; generated fallback from ${commits.length} commit(s) (${prevTag ?? "initial"}..${targetRef}).`,
    );
  }

  if (args.out) {
    const outPath = resolve(process.cwd(), args.out);
    mkdirSync(dirname(outPath), { recursive: true });
    writeFileSync(outPath, output, "utf8");
  } else {
    process.stdout.write(output);
  }
}

function scaffoldNotes(args) {
  const rawVersion = args.positional[0] || args.version;
  if (!rawVersion) {
    throw new Error("Usage: node scripts/release-notes.mjs scaffold <version> [--tag <tag>] [--force]");
  }
  const version = normalizeVersion(rawVersion);
  const tag = args.tag || version;
  const repo = args.repo || detectRepo();
  const prevTag = findPreviousTag(tag);
  const targetRef = refExists(tag) ? tag : "HEAD";
  const commits = collectCommits(prevTag, targetRef);

  const outPath = join(RELEASES_DIR, `${version}.md`);
  if (existsSync(outPath) && !args.force) {
    throw new Error(`${outPath} already exists. Pass --force to overwrite.`);
  }

  const commitRefLines =
    commits.length > 0
      ? commits.map((c) => `  - ${c.hash} ${c.subject}`).join("\n")
      : "  - (no commits found since previous tag)";

  const changelogFooter = prevTag
    ? `\n---\n\n**Full Changelog**: https://github.com/${repo}/compare/${prevTag}...${tag}\n`
    : "\n";

  const content = [
    "<!--",
    `Commits since ${prevTag ?? "initial commit"}:`,
    commitRefLines,
    "-->",
    "",
    "## 日本語",
    "",
    "### 新機能",
    "- ",
    "",
    "### 修正",
    "- ",
    "",
    "---",
    "",
    "## English",
    "",
    "### Features",
    "- ",
    "",
    "### Bug Fixes",
    "- ",
    changelogFooter.trimEnd(),
    "",
  ].join("\n");

  mkdirSync(RELEASES_DIR, { recursive: true });
  writeFileSync(outPath, content, "utf8");
  console.log(`Created ${outPath} (${commits.length} commit(s) since ${prevTag ?? "initial"})`);
}

function parseArgs(argv) {
  const [command, ...rest] = argv;
  const parsed = { command, positional: [] };
  for (let i = 0; i < rest.length; i++) {
    const token = rest[i];
    if (token === "--force") {
      parsed.force = true;
    } else if (token.startsWith("--")) {
      const key = token.slice(2);
      const val = rest[i + 1];
      if (val === undefined || val.startsWith("--")) {
        throw new Error(`Missing value for ${token}`);
      }
      parsed[key] = val;
      i += 1;
    } else {
      parsed.positional.push(token);
    }
  }
  return parsed;
}

function main() {
  const args = parseArgs(process.argv.slice(2));
  if (args.command === "resolve") {
    resolveNotes(args);
  } else if (args.command === "scaffold") {
    scaffoldNotes(args);
  } else {
    console.error(
      [
        "Usage:",
        "  node scripts/release-notes.mjs resolve --tag <tag> [--out <file>] [--repo <owner/name>]",
        "  node scripts/release-notes.mjs scaffold <version> [--tag <tag>] [--force]",
      ].join("\n"),
    );
    process.exit(1);
  }
}

try {
  main();
} catch (err) {
  console.error(err instanceof Error ? err.message : String(err));
  process.exit(1);
}
