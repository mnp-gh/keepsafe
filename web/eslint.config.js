import { defineConfig } from "eslint/config";
import reactHooks from "eslint-plugin-react-hooks";
import tseslint from "typescript-eslint";
import comments from "./eslint-rules/comments.js";

const FETCH = "Raw fetch belongs only in gateway.ts: add or use a function there, so every request goes through one place.";
const EFFECT = "useEffect belongs only in a hook file (use<Name>.ts or .tsx): move the effect into a named hook there and call that.";
const ROUTE = "Routes are called only in api.ts (gateway.ts defines Session): add a function there for this route and call it.";
const QUERY_KEY = "Query keys are written only in queries.ts: add or reuse a key there, so reads and invalidations can't drift apart.";

const only = {
  fetch: {
    files: ["src/gateway.ts"],
    globals: [{ name: "fetch", message: FETCH }],
    properties: ["globalThis", "window", "self"].map((object) => ({ object, property: "fetch", message: FETCH })),
  },
  effect: {
    files: ["src/**/use[A-Z]*.ts", "src/**/use[A-Z]*.tsx"],
    properties: [{ object: "React", property: "useEffect", message: EFFECT }],
    imports: [{ name: "react", importNames: ["useEffect"], message: EFFECT }],
  },
  route: {
    files: ["src/api.ts", "src/gateway.ts"],
    syntax: [
      {
        selector:
          "CallExpression[callee.type='MemberExpression'][callee.property.name=/^(call|send)$/][arguments.0.value=/^(GET|HEAD|POST|PUT|PATCH|DELETE)$/]",
        message: ROUTE,
      },
    ],
  },
  queryKey: {
    files: ["src/queries.ts"],
    syntax: [{ selector: "Property[key.name='queryKey'][value.type='ArrayExpression']", message: QUERY_KEY }],
  },
};

const exempt = {};
for (const [name, rule] of Object.entries(only)) for (const file of rule.files) (exempt[file] ??= []).push(name);

function restricted(except = []) {
  const kept = Object.entries(only)
    .filter(([name]) => !except.includes(name))
    .map(([, each]) => each);
  const rule = (options) => (options.length ? ["error", ...options] : "off");
  const imports = kept.flatMap((each) => each.imports ?? []);
  return {
    "no-restricted-globals": rule(kept.flatMap((each) => each.globals ?? [])),
    "no-restricted-properties": rule(kept.flatMap((each) => each.properties ?? [])),
    "no-restricted-imports": rule(imports.length ? [{ paths: imports }] : []),
    "no-restricted-syntax": rule(kept.flatMap((each) => each.syntax ?? [])),
  };
}

export default defineConfig(
  {
    files: ["src/**/*.ts", "src/**/*.tsx"],
    plugins: {
      "@typescript-eslint": tseslint.plugin,
      "react-hooks": reactHooks,
      local: { rules: { comments } },
    },
    languageOptions: {
      parser: tseslint.parser,
      parserOptions: { projectService: true, tsconfigRootDir: import.meta.dirname },
    },
    linterOptions: { noInlineConfig: true },
    rules: {
      "@typescript-eslint/no-explicit-any": "error",
      "@typescript-eslint/no-non-null-assertion": "error",
      "@typescript-eslint/consistent-type-assertions": ["error", { assertionStyle: "never" }],
      "@typescript-eslint/no-floating-promises": "error",
      "react-hooks/rules-of-hooks": "error",
      "react-hooks/exhaustive-deps": "error",
      "max-lines": ["error", 400],
      "max-lines-per-function": ["error", 80],
      "local/comments": "error",
      ...restricted(),
    },
  },
  ...Object.entries(exempt).map(([file, names]) => ({ files: [file], rules: restricted(names) })),
);
