#!/bin/sh
# hub 启动脚本：统一携带环境变量（内置 agent 名称等），保证重启后配置不回退。
GOMON_BUILTIN_AGENT_NAME=hub-agent exec ./bin/go-mon-hub
