import { registerHooks } from "node:module";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

const BUN_TEST_SHIM = `
import { describe, it, test, beforeEach, afterEach, before, after } from "node:test";
import assert from "node:assert/strict";

function isSubset(subset, superset) {
  if (Object.is(subset, superset)) return true;
  if (typeof subset !== "object" || subset === null || typeof superset !== "object" || superset === null) {
    return false;
  }
  if (Array.isArray(subset)) {
    if (!Array.isArray(superset) || subset.length !== superset.length) return false;
    return subset.every((v, i) => isSubset(v, superset[i]));
  }
  for (const key of Object.keys(subset)) {
    if (!(key in superset) || !isSubset(subset[key], superset[key])) return false;
  }
  return true;
}

function makeExpect(actual, negated = false) {
  const check = (cond, msg) => {
    if (negated ? cond : !cond) {
      throw new assert.AssertionError({ message: msg, actual });
    }
  };
  return {
    get not() {
      return makeExpect(actual, !negated);
    },
    toBe(expected) {
      if (negated) assert.notStrictEqual(actual, expected);
      else assert.strictEqual(actual, expected);
    },
    toEqual(expected) {
      if (negated) assert.notDeepStrictEqual(actual, expected);
      else assert.deepStrictEqual(actual, expected);
    },
    toHaveLength(len) {
      check(actual != null && actual.length === len, \`Expected length \${len}, got \${actual?.length}\`);
    },
    toHaveProperty(prop, value) {
      const parts = String(prop).split(".");
      let cur = actual;
      let exists = cur != null;
      for (const p of parts) {
        if (cur != null && Object.prototype.hasOwnProperty.call(Object(cur), p)) {
          cur = cur[p];
        } else {
          exists = false;
          break;
        }
      }
      if (arguments.length > 1) {
        check(exists && assert.deepStrictEqual(cur, value) === undefined, \`Expected property \${prop} to equal \${JSON.stringify(value)}\`);
      } else {
        check(exists, \`Expected object to have property \${prop}\`);
      }
    },
    toMatchObject(expected) {
      check(isSubset(expected, actual), \`Expected \${JSON.stringify(actual)} to match object \${JSON.stringify(expected)}\`);
    },
    toBeTruthy() {
      check(Boolean(actual), "Expected value to be truthy");
    },
    toBeFalsy() {
      check(!actual, "Expected value to be falsy");
    },
    toBeUndefined() {
      check(actual === undefined, "Expected undefined");
    },
    toBeDefined() {
      check(actual !== undefined, "Expected defined");
    },
    toBeNull() {
      check(actual === null, "Expected null");
    },
    toBeGreaterThan(n) {
      check(actual > n, \`Expected \${actual} > \${n}\`);
    },
    toBeGreaterThanOrEqual(n) {
      check(actual >= n, \`Expected \${actual} >= \${n}\`);
    },
    toBeLessThan(n) {
      check(actual < n, \`Expected \${actual} < \${n}\`);
    },
    toContain(item) {
      const has = typeof actual === "string" ? actual.includes(item) : Array.isArray(actual) && actual.includes(item);
      check(has, \`Expected \${JSON.stringify(actual)} to contain \${JSON.stringify(item)}\`);
    },
    toMatch(re) {
      const ok = typeof re === "string" ? String(actual).includes(re) : re.test(String(actual));
      check(ok, \`Expected \${actual} to match \${re}\`);
    },
    toThrow(expected) {
      let threw = false;
      let err;
      try {
        actual();
      } catch (e) {
        threw = true;
        err = e;
      }
      if (negated) {
        if (threw) throw new assert.AssertionError({ message: "Expected function not to throw", actual: err });
        return;
      }
      if (!threw) throw new assert.AssertionError({ message: "Expected function to throw" });
      if (expected) {
        const msg = err instanceof Error ? err.message : String(err);
        const ok = typeof expected === "string" ? msg.includes(expected) : expected.test(msg);
        if (!ok) throw new assert.AssertionError({ message: \`Expected error \${msg} to match \${expected}\` });
      }
    },
  };
}

export { describe, it, test, beforeEach, afterEach, before as beforeAll, after as afterAll };
export function expect(actual) {
  return makeExpect(actual, false);
}
`;

registerHooks({
  resolve(specifier, context, nextResolve) {
    if (specifier === "bun:test") {
      return {
        shortCircuit: true,
        url: "data:text/javascript," + encodeURIComponent(BUN_TEST_SHIM),
      };
    }
    if (
      (specifier.startsWith("./") || specifier.startsWith("../")) &&
      !specifier.endsWith(".ts") &&
      !specifier.endsWith(".tsx") &&
      !specifier.endsWith(".js") &&
      !specifier.endsWith(".json")
    ) {
      try {
        return nextResolve(specifier + ".ts", context);
      } catch {
        try {
          return nextResolve(specifier + ".tsx", context);
        } catch {
          return nextResolve(specifier, context);
        }
      }
    }
    return nextResolve(specifier, context);
  },
  load(url, context, nextLoad) {
    if (url.startsWith("file://") && url.includes("/test/") && url.endsWith(".ts")) {
      const src = readFileSync(fileURLToPath(url), "utf8").replaceAll(
        "import.meta.dir",
        "import.meta.dirname",
      );
      return {
        shortCircuit: true,
        format: "module-typescript",
        source: src,
      };
    }
    return nextLoad(url, context);
  },
});
