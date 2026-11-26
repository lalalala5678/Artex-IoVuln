import assert from "node:assert/strict";
import test from "node:test";
import { activeMention, mentionSearch, mentionToken, selectedMentions } from "./chat-mentions.ts";

test("mention trigger supports Chinese and cursor placement without hijacking email", () => {
  assert.equal(activeMention("user@example.com", 16), null);
  assert.equal(activeMention("已选 @[漏洞#1 X]", 12), null);
  assert.deepEqual(activeMention("查看@漏洞 后面的文字", 5), { start: 2, end: 5, query: "漏洞" });
  assert.equal(activeMention("@漏洞\n下一行", 8), null);
});

test("categories, Chinese aliases and keyword search", () => {
  assert.equal(mentionSearch("").categories.length, 3);
  assert.equal(mentionSearch("漏").categories[0].kind, "finding");
  assert.equal(mentionSearch("漏洞").kind, "finding");
  assert.equal(mentionSearch("漏洞SQL注入").query, "SQL注入");
  assert.equal(mentionSearch("组件 lighttpd").kind, "component");
  assert.equal(mentionSearch("企业 Example").query, "Example");
  assert.equal(mentionSearch("acme.com").kind, "");
});

test("tokens roundtrip labels and removing one reference preserves its neighbors", () => {
  const first = mentionToken({ kind: "finding", id: 12, label: "标题[1]\n描述" });
  const second = mentionToken({ kind: "component", id: 13, label: "lighttpd 1.4.35" });
  const value = `分析 ${first} 和 ${second}`;
  const selected = selectedMentions(value);
  assert.equal(selected.length, 2);
  assert.equal(selected[0].label, "漏洞 #12 · 标题（1） 描述");
  const next = value.slice(0, selected[0].start) + value.slice(selected[0].start + selected[0].token.length);
  assert.equal(selectedMentions(next)[0].token, second);
});

test("all mention kinds use stable tokens and recognize their legacy Chinese form", () => {
 const kinds = ["finding", "component", "company"];
 const legacy = ["漏洞", "组件", "企业"];
 for (const [i, kind] of kinds.entries()) {
   const token = mentionToken({kind, id:i + 1, label:"Keep 用户名称"});
   assert.ok(token.startsWith("@[" + kind + "#"));
   const english = key => "Translated " + key;
   assert.equal(selectedMentions(token, english)[0].label, "Translated mention." + kind + " #" + (i+1) + " · Keep 用户名称");
   assert.equal(selectedMentions("@[" + legacy[i] + "#" + (i+1) + "]", english)[0].label, "Translated mention." + kind + " #" + (i+1));
 }
 assert.equal(selectedMentions("@[unknown#2]").length,0);
});
test("English display names and old aliases select the same categories", () => {
 for(const [query,kind] of [["Component lighttpd","component"],["component lighttpd","component"],["Company Example","company"],["company Example","company"]]) {
   const result=mentionSearch(query); assert.equal(result.kind,kind); assert.notEqual(result.query,query);
 }
 assert.equal(mentionSearch("com").categories.length,2);
});
