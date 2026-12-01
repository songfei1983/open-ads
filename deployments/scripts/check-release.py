#!/usr/bin/env python3
"""Check release identity, file integrity and shared-profile rollback capability."""
import argparse
import hashlib
import json
from pathlib import Path, PurePosixPath
import tarfile

SHARED_CAPABILITIES={'workload-mtls-v1','revocation-journal-v1'}


def verify_release(directory,profile):
    artifact=directory/'release.tar.gz'
    expected=(directory/'SHA256SUMS').read_text().split()[0]
    if hashlib.sha256(artifact.read_bytes()).hexdigest()!=expected:
        raise RuntimeError('release archive checksum mismatch')
    manifest=json.loads((directory/'manifest.json').read_text())
    if profile=='shared' and not SHARED_CAPABILITIES.issubset(manifest.get('capabilities',[])):
        raise RuntimeError('release cannot preserve shared mTLS and revocation recovery; rollback refused')
    with tarfile.open(artifact) as archive:
        members=archive.getmembers()
        if len({m.name for m in members})!=len(members):raise RuntimeError('duplicate release archive entry')
        if {m.name for m in members}!=set(manifest['files'])|{'manifest.json'}:
            raise RuntimeError('release inventory mismatch')
        for member in members:
            if not member.isfile() or PurePosixPath(member.name).is_absolute() or '..' in PurePosixPath(member.name).parts:
                raise RuntimeError('unsafe release archive entry')
            data=archive.extractfile(member).read()
            if member.name=='manifest.json':
                if json.loads(data)!=manifest:raise RuntimeError('external release identity mismatch')
            elif hashlib.sha256(data).hexdigest()!=manifest['files'][member.name]:
                raise RuntimeError('release file checksum mismatch')
    return manifest


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--release',type=Path,required=True)
    parser.add_argument('--profile',choices=('local','shared'),required=True)
    args=parser.parse_args()
    manifest=verify_release(args.release,args.profile)
    print(json.dumps({key:manifest.get(key,[]) for key in ('revision','tree','target','capabilities')}))


if __name__=='__main__':main()
