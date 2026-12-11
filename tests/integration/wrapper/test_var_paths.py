# Copyright 2026 Canonical Ltd.
# See LICENSE file for licensing details.
"""Exercise dot-path overrides through Atelier and Terraform without a provider."""

import json
import os
import shlex
import subprocess
from pathlib import Path

import pytest

from helpers import atelier


@pytest.fixture(autouse=True)
def local_only(monkeypatch):
    monkeypatch.setenv("CHECKPOINT_DISABLE", "1")
    monkeypatch.setenv("GIT_CONFIG_NOSYSTEM", "1")
    monkeypatch.setenv("GIT_CONFIG_GLOBAL", os.devnull)
    monkeypatch.setenv("GIT_TERMINAL_PROMPT", "0")


@pytest.fixture
def module_repo(tmp_path) -> Path:
    repo = tmp_path / "path-module"
    repo.mkdir()
    (repo / "main.tf").write_text('''\
variable "ingress" {
  type = object({
    alertmanager = optional(bool, true)
    grafana      = optional(bool, true)
    prometheus   = optional(bool, true)
    tempo        = optional(bool, true)
  })
  default = {}
}

variable "routes" {
  type = map(object({
    host    = string
    enabled = optional(bool, true)
  }))
  default = {
    edge = { host = "default-edge" }
  }
}

variable "settings" {
  type = object({
    main   = optional(bool, true)
    backup = optional(bool, true)
    nested = optional(object({
      a = optional(bool, true)
      b = optional(bool, true)
    }), { a = false })
  })
  default = { backup = false }
}

variable "nullable_root" {
  type = object({ a = optional(bool, true), b = optional(bool, true) })
  nullable = false
  default = { b = false }
}

variable "nullable_nested" {
  type = object({
    nested = optional(object({ a = optional(bool, true), b = optional(bool, true) }), { b = false })
  })
  default = {}
}

variable "dynamic_map" {
  type    = map(object({ x = any }))
  default = { a = { x = 1 } }
}

variable "nested_list" {
  type    = object({ values = list(list(any)) })
  default = { values = [[1]] }
}

variable "dynamic_numbers" {
  type    = map(any)
  default = { a = 1 }
}

output "nullable_values" {
  value = { root = var.nullable_root, nested = var.nullable_nested }
}

output "values" {
  value = { ingress = var.ingress, routes = var.routes }
}

output "nested_defaults" {
  value = var.settings
}
''')
    (repo / "presets").mkdir()
    (repo / "presets" / "ci.tfvars").write_text('''\
ingress = {
  alertmanager = false
  grafana      = false
  prometheus   = false
}
routes = {
  edge    = { host = "preset-edge", enabled = false }
  backend = { host = "preset-backend" }
}
''')

    def git(*args: str) -> None:
        subprocess.run(
            ["git", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false",
             "-c", "core.hooksPath=/dev/null", *args],
            cwd=repo, check=True, capture_output=True,
            env={**os.environ, "GIT_EDITOR": "true", "EDITOR": "true"},
        )

    git("init", "-q", "-b", "main")
    git("config", "user.email", "test@example.invalid")
    git("config", "user.name", "Test")
    git("add", "-A")
    git("commit", "-q", "-m", "fixture")
    git("tag", "v1")
    return repo


def add(tmp_path, repo, flags: str = "") -> Path:
    result = atelier(f"add {shlex.quote(repo.as_uri())} --ref v1 --as fixture --dir wrapper"
                     f" --strict --yes {flags}", cwd=tmp_path, check=False)
    assert result.returncode == 0, result.stderr
    return tmp_path / "wrapper"


def apply(tmp_path, repo, flags: str = "", *, check: bool = True):
    result = atelier(f"apply {shlex.quote(repo.as_uri())} --ref v1 --as fixture"
                     f" --dir wrapper --strict {flags}", cwd=tmp_path, check=False)
    if check:
        assert result.returncode == 0, result.stderr
    return result


def values(wrapper: Path) -> dict:
    result = subprocess.run(
        ["terraform", f"-chdir={wrapper}", "output", "-json", "fixture_values"],
        stdin=subprocess.DEVNULL, check=True, capture_output=True, text=True,
    )
    return json.loads(result.stdout)


def test_preset_paths_and_whole_value_replacement(tmp_path, module_repo):
    # An add applies a repo preset first, then changes just one ingress leaf.
    wrapper = add(tmp_path, module_repo,
                  "--var-file ci --var ingress.alertmanager=true")

    # Apply updates different leaves in the existing wrapper, including a nested
    # map/object path, without losing the preset or the earlier add override.
    apply(tmp_path, module_repo,
          "--var ingress.grafana=true --var routes.edge.host=updated-edge")
    assert values(wrapper) == {
        "ingress": {"alertmanager": True, "grafana": True,
                    "prometheus": False, "tempo": True},
        "routes": {"edge": {"host": "updated-edge", "enabled": False},
                   "backend": {"host": "preset-backend", "enabled": True}},
    }

    # A whole-variable override still replaces the object. The dotted override
    # applies on top even when passed first; omitted attributes take defaults.
    apply(tmp_path, module_repo,
          "--var ingress.grafana=false --var 'ingress={alertmanager=false}'")
    assert values(wrapper) == {
        "ingress": {"alertmanager": False, "grafana": False,
                    "prometheus": True, "tempo": True},
        "routes": {"edge": {"host": "updated-edge", "enabled": False},
                   "backend": {"host": "preset-backend", "enabled": True}},
    }


def test_path_override_preserves_module_defaults(tmp_path, module_repo):
    wrapper = add(tmp_path, module_repo, "--var ingress.alertmanager=false")
    apply(tmp_path, module_repo, "--var routes.edge.enabled=false")
    assert values(wrapper) == {
        "ingress": {"alertmanager": False, "grafana": True,
                    "prometheus": True, "tempo": True},
        "routes": {"edge": {"host": "default-edge", "enabled": False}},
    }


def test_paths_preserve_effective_defaults_for_null_values(tmp_path, module_repo):
    (tmp_path / "null-values.tfvars").write_text(
        "nullable_root = null\nnullable_nested = { nested = null }\n"
    )
    wrapper = add(tmp_path, module_repo, "--var-file null-values.tfvars")
    apply(tmp_path, module_repo,
          "--var nullable_root.a=false --var nullable_nested.nested.a=false")
    result = subprocess.run(
        ["terraform", f"-chdir={wrapper}", "output", "-json", "fixture_nullable_values"],
        stdin=subprocess.DEVNULL, check=True, capture_output=True, text=True,
    )
    assert json.loads(result.stdout) == {
        "root": {"a": False, "b": False},
        "nested": {"nested": {"a": False, "b": False}},
    }


def test_paths_preserve_variable_and_nested_object_defaults(tmp_path, module_repo):
    wrapper = add(tmp_path, module_repo, "--var settings.main=false")
    apply(tmp_path, module_repo, "--var settings.nested.b=false")
    result = subprocess.run(
        ["terraform", f"-chdir={wrapper}", "output", "-json", "fixture_nested_defaults"],
        stdin=subprocess.DEVNULL, check=True, capture_output=True, text=True,
    )
    assert json.loads(result.stdout) == {
        "main": False, "backup": False, "nested": {"a": False, "b": False},
    }


@pytest.mark.parametrize("override", [
    'dynamic_map.b={x="text"}',
    'nested_list.values=[[1],[{x=2}]]',
    'dynamic_numbers.a=1/0',
])
def test_unsafe_dynamic_values_fail_without_rewriting_main(tmp_path, module_repo, override):
    wrapper = add(tmp_path, module_repo)
    main_tf = wrapper / "main.tf"
    before = main_tf.read_bytes()
    result = apply(tmp_path, module_repo, f"--var {shlex.quote(override)}", check=False)
    assert result.returncode != 0, result.stderr
    assert main_tf.read_bytes() == before


@pytest.mark.parametrize("path", ["ingress.not_an_attribute", "routes.edge.host.child"])
def test_invalid_path_fails_without_rewriting_main(tmp_path, module_repo, path):
    wrapper = add(tmp_path, module_repo, "--var-file ci")
    main_tf = wrapper / "main.tf"
    before = main_tf.read_bytes()

    # A valid override before the invalid one must not be partially persisted.
    result = apply(tmp_path, module_repo,
                   f"--var ingress.grafana=true --var {path}=false", check=False)
    assert result.returncode != 0, result.stderr
    assert path in result.stderr, result.stderr
    assert main_tf.read_bytes() == before
