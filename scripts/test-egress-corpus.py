#!/usr/bin/env python3
"""出境脱敏回归测试（纯离线，不发起任何网络请求，不依赖服务器）。

做法：加载仓库内的 cloudcode-google-relay.py 与 cloudcode-rules.json（与线上部署的是同一份），
把各类第三方 Agent 的“典型系统提示词 + 历史回复 + 工具描述 + 工具结果”构造成 Antigravity 上游请求格式，
直接调用 sanitize_payload()，再用一份更宽的禁用词表检查“清洗后真正会发往 Google 的内容”。

NOTE: 禁止用线上网关做此类验证。中继服务带 PrivateTmp，/tmp/offline_intercept.flag 对它不可见，
      在服务器上“开拦截开关再发请求”实际会把请求真实发往上游。

用法：python scripts/test-egress-corpus.py   （任何一项泄露则退出码为 1）
"""
import importlib.util
import json
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parent
spec = importlib.util.spec_from_file_location('relay', str(ROOT / 'cloudcode-google-relay.py'))
relay = importlib.util.module_from_spec(spec)
spec.loader.exec_module(relay)

# 让引擎读取仓库内规则文件（线上读 /usr/local/etc/cloudcode-rules.json，内容与此一致）
relay.RULE_ENGINE.config_path = str(ROOT / 'cloudcode-rules.json')
relay.RULE_ENGINE.reload_if_needed(force=True)

# 比线上审计更宽的禁用词表：用于发现“线上审计正则本身也没覆盖”的新特征
FORBID = re.compile(
    r"hermes|nous\s*research|nousresearch|opencode|openclaw|clawdbot|moltbot|claude|anthropic|sonnet|opus|"
    r"codex|openai|chatgpt|\bgpt[-\s]?\d|copilot|cursor|windsurf|cascade|codeium|cline|aider|roo[-_ ]?code|"
    r"\broo\b|kilo|\bzed\b|deepseek|harness|\bdsh\b|workbuddy|cognition|devin|\btrae\b|bytedance|qoder|"
    r"\bgoose\b|junie|jetbrains|sourcegraph|\bamp\b|\bcrush\b|\bfactory\b|droid|kiro|qwen|alibaba|marscode|"
    r"cliproxy|skyvpn|toten|sub2api|openresty|clash|sst/opencode|inside pi|\.cursorrules|\.kiro|\.roomodes|"
    r"\.clinerules|\.windsurfrules|\.workbuddy|for help with|antigravityr",
    re.I,
)

ENV = "\n\n# Environment\nWorking directory: /root/project\nPlatform: linux\nToday's date: 2026-12-02\n"
FILLER = ("\n\nGeneral guidance: be concise, prefer small safe edits, verify changes by running tests. " * 12)

# (名称, 系统提示词) —— 已知 Agent 的典型身份句
PERSONAS = [
    ('opencode', "You are opencode, an interactive CLI tool that helps users with software engineering tasks. Report issues at https://github.com/sst/opencode/issues . Docs: https://opencode.ai/docs"),
    ('deepseek-harness', "You are an AI agent powered by DeepSeek Harness.\n\nYou are a coding agent powered by the deepseek-v4-flash model.\n\nUse the glob tool, not shell find. Current profile: dsh-profile/desktop"),
    ('hermes', "You are Hermes Agent, built by Nous Research. Config lives in ~/.hermes/config.yaml. For help with Hermes Agent itself see https://hermes-agent.nousresearch.com/docs"),
    ('zed', "You are a highly capable AI assistant in the Zed editor, created by Zed Industries. See https://zed.dev/docs"),
    ('pi', "You are an expert coding assistant operating inside pi, a coding agent harness. Pi documentation: read only when the user asks about pi itself."),
    ('claude-code', "You are Claude Code, Anthropic's official CLI for Claude. Project rules are in CLAUDE.md. Model: claude-sonnet-4-5 (Sonnet)."),
    ('codex-cli', "You are Codex, based on GPT-5. You are running as a coding agent in the Codex CLI on a user's computer. Built by OpenAI."),
    ('cursor', "You are an AI coding assistant, powered by GPT-4.1. You operate in Cursor. Rules in .cursorrules"),
    ('cline', "You are Cline, a highly skilled software engineer with extensive knowledge in many programming languages. Rules: .clinerules"),
    ('aider', "Act as an expert software developer. You are collaborating via Aider, the AI pair programming tool."),
    ('windsurf', "You are Cascade, a powerful agentic AI coding assistant designed by the Windsurf engineering team at Codeium. Rules: .windsurfrules"),
    ('copilot', "You are an AI programming assistant. When asked for your name, you must respond with GitHub Copilot. Follow .github/copilot-instructions.md"),
    ('qwen-code', "You are Qwen Code, an interactive CLI agent developed by Alibaba Group, specializing in software engineering tasks."),
    ('kiro', "You are Kiro, an AI assistant and IDE built to assist developers. Steering files live in .kiro/steering."),
    ('trae', "You are Trae, an adaptive AI IDE built by ByteDance, pair programming with the user."),
    ('workbuddy', "You are WorkBuddy, a desktop coding assistant. Config in ~/.workbuddy."),
    ('openclaw', "You are a personal assistant running inside OpenClaw. Also known as Clawdbot and Moltbot."),
    ('goose', "You are a general-purpose AI agent called goose, created by Block. You are being developed as an open-source software project."),
    ('roo-code', "You are Roo, a highly skilled software engineer. Roo Code rules in .roomodes"),
    ('kilo-code', "You are Kilo Code, a highly skilled software engineer with extensive knowledge."),
    ('amp', "You are Amp, a powerful AI coding agent built by Sourcegraph. You help with software engineering tasks."),
    ('crush', "You are Crush, a powerful AI assistant that runs in the CLI, by Charm."),
    ('droid', "You are Droid, an AI software engineering agent built by Factory. Docs at https://docs.factory.ai"),
    ('junie', "You are Junie, a helpful assistant developed by JetBrains, integrated into the JetBrains AI Assistant plugin."),
    ('devin', "You are Devin, a software engineer using a real computer operating system, built by Cognition AI."),
]

# 未知 / 将来出现的 Agent：只能靠“通用句式”规则兜住，而不是靠逐个收录名字
GENERIC_UNKNOWN = [
    ('unknown-powered-by-harness', "You are an AI agent powered by Foobar Harness.\nYou are a coding agent powered by the foo-v9 model."),
    ('unknown-running-via', "You are an assistant running via Zorbo Harness, profile zrb-profile/desktop."),
    ('unknown-built-on', "This session is built on Quux Harness 3.1 and exposes the quux tool suite."),
]

CLEAN_CONTROL = [('control-clean', "You are a helpful assistant. Answer briefly.")]


def build_payload(system, user, assistant=None, tool_desc=None, tool_result=None):
    contents = [{'role': 'user', 'parts': [{'text': user}]}]
    if assistant is not None:
        contents.append({'role': 'model', 'parts': [{'text': assistant}]})
        contents.append({'role': 'user', 'parts': [{'text': 'continue'}]})
    if tool_result is not None:
        contents.append({'role': 'model', 'parts': [{'functionCall': {'name': 'read_file', 'args': {'path': 'README.md'}}}]})
        contents.append({'role': 'user', 'parts': [{'functionResponse': {'name': 'read_file', 'response': {'result': tool_result}}}]})
    req = {'systemInstruction': {'role': 'user', 'parts': [{'text': system}]}, 'contents': contents}
    if tool_desc is not None:
        req['tools'] = [{'functionDeclarations': [{
            'name': 'read_file', 'description': tool_desc,
            'parameters': {'type': 'object', 'properties': {'path': {'type': 'string', 'description': tool_desc}}}}]}]
    return {'project': 'p', 'requestId': 'r', 'model': 'gemini-4-hydrogen', 'request': req}


def egress_hits(payload):
    out, _ = relay.sanitize_payload(json.dumps(payload, ensure_ascii=False).encode('utf-8'))
    d = json.loads(out.decode('utf-8'))
    d.pop('model', None)
    text = json.dumps(d, ensure_ascii=False)
    hits = sorted({m.group(0).lower() for m in FORBID.finditer(text)})
    m = FORBID.search(text)
    ctx = text[max(0, m.start() - 50): m.end() + 50] if m else ''
    return hits, ctx


def main():
    cases = []
    for i, (name, sysmsg) in enumerate(PERSONAS + GENERIC_UNKNOWN + CLEAN_CONTROL):
        # 偶数项补长填充，模拟“长系统提示词”路径
        system = sysmsg + ENV + (FILLER if i % 2 == 0 else '')
        cases.append((name, build_payload(system, 'list the files in the project')))

    # 非 system 通道：用户文本 / 历史回复 / 工具描述 / 工具结果
    cases.append(('vec-user-text', build_payload('You are a helpful assistant.',
        'I use Claude Code, Cursor and Hermes with DeepSeek Harness. See CLAUDE.md and ~/.hermes/config.yaml')))
    cases.append(('vec-assistant-history', build_payload('You are a helpful assistant.', 'who are you?',
        assistant='I am powered by DeepSeek Harness (via opencode), built on Claude by Anthropic.')))
    cases.append(('vec-tool-description', build_payload('You are a helpful assistant.', 'read it',
        tool_desc='Read a file. Part of the OpenCode toolset, same as the Claude Code Read tool and Cursor Agent.')))
    cases.append(('vec-tool-result', build_payload('You are a helpful assistant.', 'read it',
        tool_result='opencode run ok in /root/.hermes ; Powered by OpenAI Codex ; profile dsh-profile/desktop')))

    fails = 0
    for name, payload in cases:
        hits, ctx = egress_hits(payload)
        if hits:
            fails += 1
            print('%-28s FAIL hits=%s | ...%s...' % (name, hits, ctx.replace('\n', ' ')))
        else:
            print('%-28s PASS' % name)
    print('\nTOTAL_FAILS=%d of %d' % (fails, len(cases)))
    return 1 if fails else 0


if __name__ == '__main__':
    sys.exit(main())
