// The macOS packaging tools use both a default import and named exports.
// plist 5 ships only named ESM exports. Expose both through CommonJS.
const plist = require('plist-upstream');
exports.parse = plist.parse;
exports.build = plist.build;
