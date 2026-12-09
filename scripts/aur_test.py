"""Hermetic AUR regressions using local Git fixtures and a fake makepkg."""

import os
import re
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


class AurTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(
            prefix="cpumon-aur-test-", dir=os.environ.get("TMPDIR")
        )
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.source = self.root / "source"
        self.remote = self.root / "remote.git"
        self.seed = self.root / "seed"
        self.checkout = self.root / "checkout"
        self.upstream = self.root / "upstream"
        self.calls = self.root / "makepkg-calls"
        for directory in ("source/scripts", "source/aur", "bin", "seed", "upstream"):
            (self.root / directory).mkdir(parents=True)
        for name in (
            "scripts/aur.sh",
            "aur/PKGBUILD",
            "aur/.SRCINFO",
            "aur/cpumon.install",
        ):
            shutil.copyfile(ROOT / name, self.source / name)
        self.env = dict(
            os.environ,
            PATH=f"{self.root / 'bin'}:{os.environ['PATH']}",
            GIT_CONFIG_NOSYSTEM="1",
            GIT_CONFIG_GLOBAL=os.devnull,
            GIT_AUTHOR_NAME="AUR test",
            GIT_AUTHOR_EMAIL="aur-test@example.invalid",
            GIT_COMMITTER_NAME="AUR test",
            GIT_COMMITTER_EMAIL="aur-test@example.invalid",
            CALL_LOG=str(self.calls),
            SOURCE_REPO=str(self.upstream),
            TMPDIR=str(self.root),
            MAKEPKG_FAILURE="",
        )
        self.stub(
            "makepkg",
            """printf '%s\\n' "$*" >> "$CALL_LOG"
case "$1:$MAKEPKG_FAILURE" in
  -g:checksum-fail) exit 42;;
  -g:empty) echo "sha256sums=('')";;
  -g:invalid) echo "sha256sums=('not-a-checksum')";;
  -g:extra) printf "sha256sums=('%064d')\\nextra\\n" 1;;
  -g:*)
    git clone --quiet --mirror "$SOURCE_REPO" cpumon || exit
    printf "sha256sums=('%064d')\\n" 1;;
  --printsrcinfo:srcinfo-fail) echo partial; exit 42;;
  --printsrcinfo:*) sed -n 's/^pkgver=/\\tpkgver = /p;s/^pkgrel=/\\tpkgrel = /p' PKGBUILD;;
  *) exit 99;;
esac
""",
        )
        if shutil.which("vercmp") is None:
            self.stub(
                "vercmp",
                """python3 - "$@" <<'PY'
import sys
def version(value):
    epoch, number = value.split(":")
    return int(epoch), tuple(map(int, number.split(".")))
left, right = map(version, sys.argv[1:])
print((left > right) - (left < right))
PY
""",
            )
        self.git("init", "--bare", "--initial-branch=master", str(self.remote))
        self.git("init", "--initial-branch=master", str(self.seed))
        self.git("-C", str(self.seed), "remote", "add", "origin", str(self.remote))
        self.publish_fixture("0.2.9")
        self.git("init", "--initial-branch=main", str(self.upstream))
        (self.upstream / "source").write_text("source fixture\n")
        self.git("-C", str(self.upstream), "add", ".")
        self.git("-C", str(self.upstream), "commit", "-m", "source fixture")
        self.git("-C", str(self.upstream), "tag", "v0.2.10")
        self.commit = self.git("-C", str(self.upstream), "rev-parse", "HEAD")

    def stub(self, name, body):
        path = self.root / "bin" / name
        path.write_text("#!/bin/sh\n" + body)
        path.chmod(0o755)

    def run_command(self, *args):
        return subprocess.run(
            args,
            check=False,
            cwd=self.source,
            env=self.env,
            input="",
            text=True,
            capture_output=True,
            timeout=15,
        )

    def git(self, *args):
        result = self.run_command("git", *args)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        return result.stdout.strip()

    def publish_fixture(self, version, epoch=0):
        pkg = (self.source / "aur/PKGBUILD").read_text()
        pkg = re.sub(r"^pkgver=.*$", f"pkgver={version}", pkg, flags=re.MULTILINE)
        pkg = re.sub(r"^pkgrel=.*$", "pkgrel=7", pkg, flags=re.MULTILINE)
        (self.seed / "PKGBUILD").write_text(pkg)
        (self.seed / ".SRCINFO").write_text(
            f"pkgbase = cpumon\n\tpkgver = {version}\n\tpkgrel = 7\n\tepoch = {epoch}\n"
        )
        shutil.copyfile(
            self.source / "aur/cpumon.install", self.seed / "cpumon.install"
        )
        self.git("-C", str(self.seed), "add", ".")
        self.git("-C", str(self.seed), "commit", "-m", "fixture")
        self.git("-C", str(self.seed), "push", "origin", "HEAD:master")

    def aur(self, tag="v0.2.10", commit=None):
        return self.run_command(
            "bash",
            "scripts/aur.sh",
            tag,
            self.commit if commit is None else commit,
            str(self.checkout),
            str(self.remote),
        )

    def remote_head(self):
        return self.git("--git-dir", str(self.remote), "rev-parse", "master")

    def test_new_version_generates_metadata_without_changing_template(self):
        before = {
            name: (self.source / "aur" / name).read_bytes()
            for name in ("PKGBUILD", ".SRCINFO")
        }
        result = self.aur()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        pkg = (self.checkout / "PKGBUILD").read_text()
        self.assertIn("pkgver=0.2.10\n", pkg)
        self.assertIn("pkgrel=1\n", pkg)
        self.assertIn("sha256sums=('" + "0" * 63 + "1')", pkg)
        self.assertIn("pkgver = 0.2.10", (self.checkout / ".SRCINFO").read_text())
        self.assertEqual(self.calls.read_text().splitlines(), ["-g", "--printsrcinfo"])
        self.assertEqual(
            self.remote_head(),
            self.git("-C", str(self.checkout), "rev-parse", "HEAD"),
        )
        for name, data in before.items():
            self.assertEqual((self.source / "aur" / name).read_bytes(), data)

    def test_equal_and_older_tags_are_noops_even_with_higher_pkgrel(self):
        for version in ("0.2.10", "0.2.11"):
            with self.subTest(version=version):
                self.publish_fixture(version)
                head = self.remote_head()
                result = self.aur()
                self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
                self.assertIn("skipping v0.2.10", result.stdout)
                self.assertEqual(self.remote_head(), head)
                self.assertIn("pkgrel=7\n", (self.checkout / "PKGBUILD").read_text())
                self.assertFalse(self.calls.exists())

    def test_published_epoch_prevents_downgrade(self):
        self.publish_fixture("0.2.9", epoch=1)
        head = self.remote_head()
        result = self.aur("v9.0.0")
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertEqual(self.remote_head(), head)
        self.assertFalse(self.calls.exists())

    def test_invalid_tags_fail_before_cloning(self):
        for tag in ("", "1.2.3", "v01.2.3", "v1.2.3-rc1", "v1.2.3\nx"):
            with self.subTest(tag=tag):
                result = self.aur(tag=tag)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("release tag vX.Y.Z", result.stderr)
                self.assertFalse(self.checkout.exists())
                self.assertFalse(self.calls.exists())

    def test_invalid_commit_fails_before_cloning(self):
        for commit in ("", "abc", "0" * 39, "g" * 40):
            with self.subTest(commit=commit):
                result = self.aur(commit=commit)
                self.assertNotEqual(result.returncode, 0)
                self.assertIn("commit SHA", result.stderr)
                self.assertFalse(self.checkout.exists())

    def test_generation_failures_leave_published_metadata_untouched(self):
        head = self.remote_head()
        for failure in ("checksum-fail", "empty", "invalid", "extra", "srcinfo-fail"):
            with self.subTest(failure=failure):
                self.env["MAKEPKG_FAILURE"] = failure
                result = self.aur()
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assertEqual(self.remote_head(), head)
                for name in ("PKGBUILD", ".SRCINFO", "cpumon.install"):
                    self.assertEqual(
                        (self.checkout / name).read_bytes(),
                        (self.seed / name).read_bytes(),
                    )
                self.assertEqual(
                    self.git("-C", str(self.checkout), "status", "--porcelain"), ""
                )
                self.assertFalse(list(self.root.glob("cpumon-aur.*")))

    def test_moved_source_tag_cannot_publish_different_commit(self):
        (self.upstream / "source").write_text("different source\n")
        self.git("-C", str(self.upstream), "commit", "-am", "move source")
        self.git("-C", str(self.upstream), "tag", "--force", "v0.2.10")
        result = self.aur()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("does not match release commit", result.stderr)
        self.assertNotIn("--printsrcinfo", self.calls.read_text())
        self.assertEqual(
            self.git("-C", str(self.checkout), "status", "--porcelain"), ""
        )

    def test_annotated_source_tag_resolves_to_release_commit(self):
        self.git(
            "-C",
            str(self.upstream),
            "tag",
            "--force",
            "--annotate",
            "v0.2.10",
            "--message",
            "annotated fixture",
        )
        result = self.aur()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    @unittest.skipUnless(
        shutil.which("makepkg") and os.geteuid() != 0,
        "real makepkg requires Arch and a non-root user",
    )
    def test_real_makepkg_downloads_and_verifies_the_same_tag_commit(self):
        (self.root / "bin/makepkg").unlink()
        template = self.source / "aur/PKGBUILD"
        pkg = re.sub(
            r"^source=.*$",
            f'source=("$pkgname::git+file://{self.upstream}#tag=v$pkgver")',
            template.read_text(),
            flags=re.MULTILINE,
        )
        template.write_text(pkg)
        result = self.aur()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("pkgver = 0.2.10", (self.checkout / ".SRCINFO").read_text())
        self.assertNotIn(
            "sha256sums=('" + "0" * 63 + "1')",
            (self.checkout / "PKGBUILD").read_text(),
        )
        self.assertEqual(
            self.git("-C", str(self.checkout), "rev-parse", "HEAD"),
            self.remote_head(),
        )

    def test_failed_push_can_be_retried_without_extra_commit_or_pkgrel_bump(self):
        hook = self.remote / "hooks/pre-receive"
        hook.write_text("#!/bin/sh\nexit 1\n")
        hook.chmod(0o755)
        result = self.aur()
        self.assertNotEqual(result.returncode, 0, result.stdout)
        prepared = self.git("-C", str(self.checkout), "rev-parse", "HEAD")
        self.assertNotEqual(self.remote_head(), prepared)
        hook.unlink()
        for _ in range(2):
            result = self.aur()
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertEqual(self.remote_head(), prepared)
            self.assertEqual(
                self.git("-C", str(self.checkout), "rev-parse", "HEAD"), prepared
            )
            self.assertIn("pkgrel=1\n", (self.checkout / "PKGBUILD").read_text())

    def test_racing_newer_publication_rejects_push_then_retry_is_noop(self):
        original = self.remote_head()
        self.publish_fixture("0.2.11")
        newer = self.remote_head()
        self.git(
            "--git-dir", str(self.remote), "update-ref", "refs/heads/master", original
        )
        makepkg = self.root / "bin/makepkg"
        makepkg.write_text(
            makepkg.read_text().replace(
                "#!/bin/sh\n",
                f'#!/bin/sh\ngit -C "{self.seed}" push origin HEAD:master || exit\n',
                1,
            )
        )
        result = self.aur()
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertIn("rejected", result.stderr)
        self.assertEqual(self.remote_head(), newer)
        result = self.aur()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        self.assertIn("skipping v0.2.10", result.stdout)
        self.assertEqual(self.remote_head(), newer)


if __name__ == "__main__":
    unittest.main()
