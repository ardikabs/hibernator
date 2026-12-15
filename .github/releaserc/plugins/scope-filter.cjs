const path = require("path");
const { execFileSync } = require("child_process");
const { Transform } = require("stream");

// Files touched by a commit. Throws when git fails: a commit whose files are unknown
// must not be silently dropped from a release.
const changedFiles = (hash, cwd) =>
  execFileSync(
    "git",
    ["diff-tree", "--no-commit-id", "--name-only", "-r", "-m", "--root", hash],
    { encoding: "utf8", cwd: cwd || process.cwd() }
  ).split("\n").filter(Boolean);

// True when the commit alone would cause a minor or major bump: a feature, or a breaking change.
const isMinorOrMajor = (chunk) =>
  /^feat(\(.*?\))?!?:/.test(chunk.subject || "") ||
  /^\w+(\(.*?\))?!:/.test(chunk.subject || "") ||
  /^BREAKING[ -]CHANGE:/m.test(chunk.body || "");

module.exports = {
  verifyConditions: (pluginConfig, context) => {
    const {
        scopes = [],              // Allow list
        excludeScopes = [],         // Block list
        filterOutMissingScope = false
      } = pluginConfig;

      const { logger } = context;

      // Path override, set through the SCOPE_FILTER_PATHS environment variable
      // (comma-separated path prefixes). When set, a commit that touches any of
      // these paths is included whatever its scope. The scopes allow list still
      // applies to every other commit.
      //
      // Path-matched commits only release as a group, and only at minor or above:
      // if none of them is a feature or a breaking change they are all dropped,
      // so a patch-only change never triggers a release this way. When one is,
      // all of them are kept so the release notes stay complete.
      const includePaths = (process.env.SCOPE_FILTER_PATHS || "")
        .split(",")
        .map((p) => p.trim())
        .filter(Boolean);

      Object.keys(require.cache)
        .filter((m) =>
          path
            .posix
            .normalize(m.replace(/\\/g, "/"))
            .endsWith("/node_modules/git-log-parser/src/index.js")
        )
        .forEach((moduleName) => {
          const originalParse = require.cache[moduleName].exports.parse;

          require.cache[moduleName].exports.parse = (config, options) => {
            const stream = originalParse(config, options);
            const cwd = options && options.cwd;

            // Commits matched only by path, held back until the whole range is seen.
            const pathMatched = [];
            let pathReleasable = false;

            return stream.pipe(
              new Transform({
                objectMode: true,
                flush(callback) {
                  if (pathReleasable) {
                    pathMatched.forEach((chunk) => this.push(chunk));
                  } else if (pathMatched.length > 0) {
                    logger.log(
                      `[Filter] ⏭ Dropped ${pathMatched.length} path-matched commit(s): none is a feature or breaking change`
                    );
                  }
                  callback();
                },
                transform(chunk, enc, callback) {
                  const subject = chunk.subject || "";

                  // 🔥 0️⃣ Global Skip Rules (highest priority)
                  if (
                    subject.includes("[skip release]") ||
                    subject.includes("[skip ci]")
                  ) {
                    logger.log(
                      `[Filter] ⏭ Skipped: ${chunk.commit.short} (contains skip directive)`
                    );
                    return callback();
                  }

                  // Extract scope from Conventional Commit subject
                  const scopeMatch = subject.match(/^\w+\((.*?)\):/);
                  const currentScope = scopeMatch ? scopeMatch[1] : "";

                  const hasIncludeFilter = Array.isArray(scopes) && scopes.length > 0;
                  const hasExcludeFilter = Array.isArray(excludeScopes) && excludeScopes.length > 0;

                  // 🔥 If no filters at all → return early
                  if (!hasIncludeFilter && !hasExcludeFilter) {
                    this.push(chunk);
                    return callback();
                  }

                  // 1️⃣ Exclusion (always priority if defined)
                  if (hasExcludeFilter && excludeScopes.includes(currentScope)) {
                    logger.log(
                      `[Filter] ❌ Excluded: ${chunk.commit.short} (scope "${currentScope}")`
                    );
                    return callback();
                  }

                  // 2️⃣ Inclusion (only if defined)
                  if (hasIncludeFilter) {
                    const allowed = scopes.slice();

                    if (!filterOutMissingScope && !allowed.includes("")) {
                      allowed.push("");
                    }

                    if (!allowed.includes(currentScope)) {
                      if (
                        includePaths.length > 0 &&
                        changedFiles(chunk.commit.long, cwd).some((file) =>
                          includePaths.some((prefix) => file.startsWith(prefix))
                        )
                      ) {
                        logger.log(
                          `[Filter] 🔎 Matched by path: ${chunk.commit.short} (scope "${currentScope}")`
                        );
                        pathMatched.push(chunk);
                        pathReleasable = pathReleasable || isMinorOrMajor(chunk);
                        return callback();
                      }

                      logger.log(
                        `[Filter] ❌ Filtered: ${chunk.commit.short} (scope "${currentScope}")`
                      );
                      return callback();
                    }
                  }

                  this.push(chunk);
                  callback();
                },
              })
            );
          };
        });
  },
};