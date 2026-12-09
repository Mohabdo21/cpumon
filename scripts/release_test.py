"""Hermetic release regressions. No builds, downloads, or network pushes."""

import os
import re
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="cpumon-release-")
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        for name in ("scripts", "aur", "bin", "dist", "published"):
            (self.root / name).mkdir()
        for name in (
            "Makefile",
            "main.go",
            "scripts/release.sh",
            "scripts/release-assets.sh",
            "aur/PKGBUILD",
            "aur/.SRCINFO",
            "aur/cpumon.install",
        ):
            shutil.copyfile(ROOT / name, self.root / name)
        self.env = dict(
            os.environ,
            PATH=f"{self.root / 'bin'}:{os.environ['PATH']}",
            TMPDIR=str(self.root),
        )
        self.stub(
            "git",
            'printf "%s\\n" "$*" >> git-calls\n'
            """case "$*" in
  "status --porcelain --untracked-files=all") printf '%s' "${TEST_STATUS-}";;
  "rev-parse --abbrev-ref HEAD") echo "${TEST_BRANCH-main}";;
  "rev-parse HEAD") echo abc123;;
  "rev-parse --short HEAD") echo abc123;;
  "ls-remote --exit-code --refs origin refs/heads/main")
    printf '%s\\trefs/heads/main\\n' "${TEST_REMOTE_HEAD-abc123}";;
  "ls-remote --tags origin refs/tags/"*)
    printf '%s' "${TEST_REMOTE_TAG-}";;
  "tag --list "*) printf '%s' "${TEST_LOCAL_TAG-}";;
  "tag --merged HEAD --list v* --sort=-version:refname")
    printf '%s' "${TEST_TAGS-v0.2.12}";;
  "tag -a "*|"push --no-follow-tags origin refs/tags/"*|pull) exit 0;;
  "diff --quiet "*) exit 0;;
  *) echo "Unexpected git command: $*" >&2; exit 99;;
esac
""",
        )
        self.stub("go", "exit 99\n")
        self.stub("gh", "exit 99\n")
        self.stub(
            "makepkg",
            """case "$1" in
  -g) printf "sha256sums=('%064d')\\n" 1;;
  --printsrcinfo) cat PKGBUILD;;
  *) exit 99;;
esac
""",
        )
        pkg_path = self.root / "aur/PKGBUILD"
        pkg = re.sub(r"^pkgver=.*$", "pkgver=0.2.10", pkg_path.read_text(), flags=re.M)
        pkg = re.sub(r"^pkgrel=.*$", "pkgrel=1", pkg, flags=re.M)
        pkg_path.write_text(pkg)
        (self.root / "published/PKGBUILD").write_text(
            pkg.replace("pkgver=0.2.10", "pkgver=0.2.9").replace("pkgrel=1", "pkgrel=7")
        )
        (self.root / "published/.SRCINFO").write_text("pkgver = 0.2.9\npkgrel = 7\n")

    def stub(self, name, body):
        path = self.root / "bin" / name
        path.write_text("#!/bin/sh\n" + body)
        path.chmod(0o755)

    def run_command(self, *args, input=""):
        return subprocess.run(
            args,
            cwd=self.root,
            env=self.env,
            input=input,
            text=True,
            capture_output=True,
            timeout=15,
        )

    def release(self, *args, input=""):
        return self.run_command("bash", "scripts/release.sh", *args, input=input)

    def git_calls(self):
        path = self.root / "git-calls"
        return path.read_text() if path.exists() else ""

    def assert_no_tag_or_push(self):
        calls = self.git_calls().splitlines()
        self.assertFalse(
            any(line.startswith(("tag -a ", "push ")) for line in calls), calls
        )

    def aur_update(self, input=""):
        return self.run_command(
            "make",
            "aur-update",
            f"AUR_DIR={self.root / 'published'}",
            "RELEASE_VERSION=v0.2.10",
            input=input,
        )

    def test_manifest_hashes_only_binaries_on_repeated_build(self):
        self.stub(
            "go",
            """while [ "$#" -gt 0 ]; do
  if [ "$1" = -o ]; then printf '%s\\n' "$2" > "$2"; exit; fi
  shift
done
exit 99
""",
        )
        for name in (
            "cpumon-linux-amd64",
            "cpumon-linux-arm64",
            "checksums.txt",
            "unrelated",
        ):
            (self.root / "dist" / name).write_text(name)
        for _ in range(2):
            result = self.run_command(
                "bash", "scripts/release-assets.sh", "v9.8.7", "a" * 40
            )
            self.assertEqual(result.returncode, 0, result.stderr)
        manifest = (self.root / "dist/checksums.txt").read_text().splitlines()
        self.assertEqual(
            [line.split()[-1] for line in manifest],
            ["cpumon-linux-amd64", "cpumon-linux-arm64"],
        )
        result = self.run_command("bash", "-c", "cd dist && sha256sum -c checksums.txt")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_release_only_tags_and_pushes_published_main(self):
        before = {
            name: (self.root / name).read_bytes()
            for name in ("main.go", "aur/PKGBUILD", "aur/.SRCINFO")
        }
        result = self.release("v9.8.7")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        mutations = [
            line
            for line in self.git_calls().splitlines()
            if line.startswith(("tag -a ", "push ", "commit ", "add "))
        ]
        self.assertEqual(
            mutations,
            [
                "tag -a v9.8.7 abc123 -m v9.8.7",
                "push --no-follow-tags origin refs/tags/v9.8.7:refs/tags/v9.8.7",
            ],
        )
        self.assertFalse((self.root / "dist/checksums.txt").exists())
        for name, contents in before.items():
            self.assertEqual((self.root / name).read_bytes(), contents)

    def test_release_rejects_dirty_inputs(self):
        for status in ("?? unexpected.go", " M main.go", "M  main.go"):
            with self.subTest(status=status):
                self.env["TEST_STATUS"] = status
                result = self.release("v9.8.7")
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assertIn("uncommitted", result.stderr)
                self.assert_no_tag_or_push()

    def test_release_rejects_non_main_or_unpublished_head(self):
        for name, value in (
            ("TEST_BRANCH", "feature"),
            ("TEST_BRANCH", "HEAD"),
            ("TEST_REMOTE_HEAD", "other-commit"),
        ):
            with self.subTest(name=name, value=value):
                self.env[name] = value
                result = self.release("v9.8.7")
                del self.env[name]
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assert_no_tag_or_push()

    def test_release_requires_strict_version(self):
        versions = (
            "9.8.7",
            "v9.8",
            "v9.8.7-rc1",
            "v9.8.7+build",
            "v09.8.7",
            "v9.08.7",
            "v9.8.07",
            "v9.8.7\n",
            "--force",
            "v1.2.*",
        )
        cases = [((version,), "") for version in versions]
        cases.append(((), "1.2.3\n"))
        for args, input in cases:
            with self.subTest(args=args, input=input):
                result = self.release(*args, input=input)
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assertIn("vX.Y.Z", result.stderr)
                self.assert_no_tag_or_push()

    def test_release_rejects_extra_arguments_or_prompt_eof(self):
        for args in (("v9.8.7", "--force"), ()):
            with self.subTest(args=args):
                result = self.release(*args)
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assert_no_tag_or_push()

    def test_release_suggests_patch_or_accepts_override(self):
        for answer, expected in (("\n", "v0.2.13"), ("v1.0.0\n", "v1.0.0")):
            with self.subTest(answer=answer):
                result = self.release(input=answer)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn(f"tag -a {expected} abc123", self.git_calls())

    def test_release_suggestion_uses_strict_tags_or_initial_patch(self):
        for tags, expected in (
            ("v99.0.0-rc1\nv2.3.4\nv0.2.12", "v2.3.5"),
            ("", "v0.0.1"),
        ):
            with self.subTest(tags=tags):
                self.env["TEST_TAGS"] = tags
                result = self.release(input="\n")
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn(f"tag -a {expected} abc123", self.git_calls())

    def test_release_never_replaces_local_or_remote_tags(self):
        for name in ("TEST_LOCAL_TAG", "TEST_REMOTE_TAG"):
            with self.subTest(name=name):
                self.env[name] = "v9.8.7"
                result = self.release("v9.8.7", input="y\n")
                del self.env[name]
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assertIn("already exists", result.stderr)
                self.assert_no_tag_or_push()

    def test_release_rejects_ambiguous_version_variable(self):
        result = self.run_command("make", "-n", "release", "VERSION=v9.8.7")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertIn("RELEASE_VERSION", result.stderr)

    def test_preflight_stops_if_cleanliness_check_fails(self):
        self.stub(
            "git",
            'case "$1" in status) exit 42;; rev-parse) echo main;; esac\n',
        )
        result = self.release("v9.8.7")
        self.assertEqual(result.returncode, 42, result.stdout + result.stderr)
        self.assert_no_tag_or_push()

    def test_remote_query_errors_stop_before_tagging(self):
        body = (self.root / "bin/git").read_text().split("\n", 1)[1]
        for command in (
            "ls-remote --exit-code --refs origin refs/heads/main",
            "ls-remote --tags origin refs/tags/v9.8.7",
        ):
            with self.subTest(command=command):
                self.stub("git", f'[ "$*" != "{command}" ] || exit 42\n' + body)
                result = self.release("v9.8.7")
                self.assertEqual(result.returncode, 42, result.stderr)
                self.assert_no_tag_or_push()

    def test_failed_push_never_deletes_or_force_pushes_tag(self):
        body = (self.root / "bin/git").read_text().split("\n", 1)[1]
        self.stub("git", 'if [ "$1" = push ]; then exit 42; fi\n' + body)
        result = self.release("v9.8.7")
        self.assertEqual(result.returncode, 42, result.stderr)
        self.assertIn("tag -a v9.8.7", self.git_calls())
        self.assertNotIn("--force", self.git_calls())
        self.assertNotIn("tag -d", self.git_calls())

    def test_release_against_isolated_local_remote(self):
        (self.root / "bin/git").unlink()
        self.env = {
            name: value
            for name, value in self.env.items()
            if not name.startswith("GIT_")
        }
        self.env.update(
            GIT_CONFIG_NOSYSTEM="1",
            GIT_CONFIG_GLOBAL="/dev/null",
            GIT_TERMINAL_PROMPT="0",
        )
        remote = tempfile.TemporaryDirectory(prefix="cpumon-origin-")
        self.addCleanup(remote.cleanup)

        def git(*args):
            result = self.run_command("git", *args)
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            return result.stdout.strip()

        git("init", "--initial-branch=main")
        git("config", "user.email", "release-test@example.invalid")
        git("config", "user.name", "Release test")
        git("init", "--bare", "--initial-branch=main", remote.name)
        git("remote", "add", "origin", remote.name)
        git("add", ".")
        git("commit", "-m", "fixture")
        git("push", "origin", "main")
        git("tag", "-a", "v8.0.0", "-m", "unpublished")
        git("config", "push.followTags", "true")
        head = git("rev-parse", "HEAD")
        result = self.release("v9.8.7")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(git("rev-parse", "HEAD"), head)
        self.assertEqual(git("status", "--porcelain"), "")
        self.assertEqual(git("cat-file", "-t", "refs/tags/v9.8.7"), "tag")
        self.assertEqual(
            git("--git-dir=" + remote.name, "rev-parse", "refs/tags/v9.8.7^{}"),
            head,
        )
        self.assertEqual(git("--git-dir=" + remote.name, "tag", "--list"), "v9.8.7")
        tag = git("rev-parse", "refs/tags/v9.8.7")
        result = self.release("v9.8.7", input="y\n")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertEqual(git("rev-parse", "refs/tags/v9.8.7"), tag)

    def test_new_version_does_not_prompt_for_pkgrel(self):
        result = self.aur_update()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertNotIn("Increment pkgrel", result.stdout)
        self.assertIn("Version changed: 0.2.9 -> 0.2.10", result.stdout)
        pkg = (self.root / "published/PKGBUILD").read_text()
        self.assertIn("pkgrel=1\n", pkg)
        self.assertIn("sha256sums=('" + "0" * 63 + "1')", pkg)
        for name in ("PKGBUILD", ".SRCINFO"):
            self.assertEqual(
                (self.root / "aur" / name).read_text(),
                (self.root / "published" / name).read_text(),
            )

    def test_same_version_preserves_or_increments_existing_pkgrel(self):
        for answer, expected in (("n", 7), ("y", 8)):
            with self.subTest(answer=answer):
                path = self.root / "published/PKGBUILD"
                path.write_text(
                    (self.root / "aur/PKGBUILD")
                    .read_text()
                    .replace("pkgrel=1", "pkgrel=7")
                )
                result = self.aur_update(input=answer + "\n")
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn(f"pkgrel={expected}\n", path.read_text())

    def test_checksum_failure_never_overwrites_canonical_metadata(self):
        for body in (
            "exit 42\n",
            "echo \"sha256sums=('')\"\n",
            "echo \"sha256sums=('not-a-checksum')\"\n",
        ):
            with self.subTest(body=body):
                before = {
                    name: (self.root / "aur" / name).read_bytes()
                    for name in ("PKGBUILD", ".SRCINFO")
                }
                self.stub(
                    "makepkg",
                    'case "$1" in\n-g) '
                    + body
                    + ";;\n--printsrcinfo) cat PKGBUILD;;\nesac\n",
                )
                result = self.run_command(
                    "make",
                    "aur-publish",
                    f"AUR_DIR={self.root / 'published'}",
                    "RELEASE_VERSION=v0.2.10",
                    input="n\n",
                )
                self.assertNotEqual(result.returncode, 0, result.stdout)
                calls = (self.root / "published/git-calls").read_text()
                self.assertNotIn("push", calls)
                self.assertNotIn("commit", calls)
                for name, data in before.items():
                    self.assertEqual((self.root / "aur" / name).read_bytes(), data)

    def test_srcinfo_failure_does_not_publish_partial_metadata(self):
        self.stub(
            "makepkg",
            """case "$1" in
  -g) printf "sha256sums=('%064d')\\n" 1;;
  --printsrcinfo) echo partial; exit 42;;
esac
""",
        )
        before = (self.root / "aur/.SRCINFO").read_bytes()
        published_before = (self.root / "published/.SRCINFO").read_bytes()
        result = self.aur_update()
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertEqual((self.root / "aur/.SRCINFO").read_bytes(), before)
        self.assertEqual(
            (self.root / "published/.SRCINFO").read_bytes(),
            published_before,
        )
        self.assertFalse((self.root / "published/.SRCINFO.tmp").exists())


if __name__ == "__main__":
    unittest.main()
