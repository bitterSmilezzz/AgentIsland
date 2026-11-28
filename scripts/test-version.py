#!/usr/bin/env python3
"""Exercise the real version gate against independently changed release inputs."""
import shutil
import subprocess
import tempfile
from pathlib import Path

with tempfile.TemporaryDirectory(prefix='agentisland-version-') as name:
    root = Path(name)
    (root / 'scripts').mkdir()
    (root / 'go-desktop/internal/version').mkdir(parents=True)
    verifier = root / 'scripts/check-version.py'
    shutil.copyfile(Path(__file__).with_name('check-version.py'), verifier)
    files = {
        'VERSION': '1.2.3\n',
        'go-desktop/internal/version/version.go': 'package version\n\nconst Version = "1.2.3"\n',
        'CHANGELOG.md': '## [1.2.3]\n',
        'README.md': '本文档描述 **v1.2.3**\n',
    }
    for file, content in files.items():
        (root / file).write_text(content)
    def run(version='1.2.3'):
        return subprocess.run(['python3', str(verifier), version], capture_output=True, text=True)
    assert run().returncode == 0
    for file, content in files.items():
        (root / file).write_text(content.replace('1.2.3', '1.2.4'))
        assert run().returncode != 0, f'{file} drift was accepted'
        (root / file).write_text(content)
    assert run('invalid').returncode != 0
print('✓ 版本门禁：一致通过，四处独立漂移与非法版本均拒绝')
