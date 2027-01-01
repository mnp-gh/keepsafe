const declarations = new Set(["ClassDeclaration", "TSInterfaceDeclaration", "TSTypeAliasDeclaration", "TSEnumDeclaration", "TSModuleDeclaration"]);
const exports = new Set(["ExportNamedDeclaration", "ExportDefaultDeclaration"]);
const members = new Set([
  "MethodDefinition",
  "PropertyDefinition",
  "TSAbstractMethodDefinition",
  "TSAbstractPropertyDefinition",
  "TSPropertySignature",
  "TSMethodSignature",
  "TSEnumMember",
]);

function exported(node) {
  return !!node.parent && exports.has(node.parent.type);
}

function publicMember(node) {
  if (node.accessibility === "private" || node.key?.type === "PrivateIdentifier") return false;
  let up = node.parent;
  while (up && !declarations.has(up.type)) up = up.parent;
  return !!up && exported(up);
}

function documents(node) {
  if (exports.has(node.type)) return true;
  if (members.has(node.type)) return publicMember(node);
  return false;
}

/** Bans every comment but JSDoc on an exported symbol, like the Go comment ban. */
export default {
  meta: {
    type: "problem",
    messages: {
      banned:
        "Only JSDoc (/** ... */) on an exported symbol is allowed. Make the code say it with a clearer name or a smaller function, and put rationale in an ADR, the issue or the commit message.",
    },
    schema: [],
  },
  create(context) {
    const source = context.sourceCode;
    return {
      Program() {
        for (const comment of source.getAllComments()) {
          if (comment.type === "Line" && comment.value.startsWith("/ <reference ")) continue;
          if (comment.type === "Block" && comment.value.startsWith("*") && attached(source, comment)) continue;
          context.report({ loc: comment.loc, messageId: "banned" });
        }
      },
    };
  },
};

function attached(source, comment) {
  const next = source.getTokenAfter(comment, { includeComments: true });
  if (!next || next.type === "Block" || next.type === "Line") return false;
  let node = source.getNodeByRangeIndex(next.range[0]);
  while (node && node.range[0] === next.range[0]) {
    if (documents(node)) return true;
    node = node.parent;
  }
  return false;
}
