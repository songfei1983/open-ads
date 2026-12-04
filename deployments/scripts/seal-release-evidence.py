#!/usr/bin/env python3
"""Stream private release evidence into an authenticated CMS envelope."""
import argparse
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tarfile

MAX_BYTES=256*1024**2


def seal(root, recipient, output, revision):
    root,recipient,output=root.resolve(),recipient.resolve(),output.resolve()
    if not root.is_dir() or output.is_relative_to(root) or not re.fullmatch('[0-9a-f]{40}',revision):
        raise ValueError('invalid evidence paths or revision')
    report=json.loads((root/'report.json').read_text())
    if (report.get('candidate') or {}).get('revision',revision)!=revision:raise ValueError('evidence revision mismatch')
    subprocess.run(['openssl','x509','-in',str(recipient),'-checkend','3600','-noout'],check=True,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
    der=subprocess.check_output(['openssl','x509','-in',str(recipient),'-outform','DER'])
    output.mkdir(mode=0o700,parents=True,exist_ok=False)
    partial=output/'evidence.cms.partial'
    def include(member):
        parts=Path(member.name).parts[1:]
        if not parts:return member
        # Source and release binaries are reproducible from the immutable commit.
        if parts[0] in ('source','source.tar','candidate-files') or parts[-1]=='release.tar.gz':return None
        path=root.joinpath(*parts)
        if member.isfile():
            with path.open('rb') as stream:
                if stream.read(4)==b'\x7fELF':return None
        return member
    with (output/'encryption.log').open('wb') as log:
        process=subprocess.Popen(['openssl','cms','-encrypt','-binary','-stream','-aes-256-gcm','-outform','DER',
            '-out',str(partial),'-recip',str(recipient),'-keyopt','rsa_padding_mode:oaep',
            '-keyopt','rsa_oaep_md:sha256','-keyopt','rsa_mgf1_md:sha256'],stdin=subprocess.PIPE,stderr=log)
        try:
            with gzip.GzipFile(filename='',fileobj=process.stdin,mode='wb',compresslevel=1,mtime=0) as compressed:
                with tarfile.open(fileobj=compressed,mode='w|') as archive:archive.add(root,arcname='evidence',filter=include)
            process.stdin.close()
            if process.wait(timeout=180)!=0:raise RuntimeError('evidence encryption failed')
            if partial.stat().st_size>MAX_BYTES:raise RuntimeError('encrypted evidence exceeds upload budget')
            cipher=output/'evidence.cms';partial.replace(cipher);cipher.chmod(0o600)
        except BaseException:
            if process.poll() is None:process.kill();process.wait()
            partial.unlink(missing_ok=True)
            raise
    with cipher.open('rb') as stream:digest=hashlib.file_digest(stream,'sha256').hexdigest()
    inventory={'revision':revision,'status':report.get('status') if report.get('status') in ('passed','failed','running','diagnostic-completed') else 'unknown',
               'cipher':'CMS AES-256-GCM / RSA-OAEP-SHA256','cipher_bytes':cipher.stat().st_size,'cipher_sha256':digest,
               'recipient_certificate_sha256':hashlib.sha256(der).hexdigest(),
               'private_report_sha256':hashlib.sha256((root/'report.json').read_bytes()).hexdigest(),
               'scope':'dynamic reports/logs/configuration/certificates/restore evidence; reproducible source and binaries excluded; Docker volumes not exported',
               'release_approved':False}
    (output/'inventory.json').write_text(json.dumps(inventory,indent=2)+'\n')
    return inventory


def main():
    parser=argparse.ArgumentParser(description=__doc__)
    for name in ('root','recipient','output'):parser.add_argument('--'+name,type=Path,required=True)
    parser.add_argument('--revision',required=True);args=parser.parse_args();os.umask(0o077)
    result=seal(args.root,args.recipient,args.output,args.revision)
    print('Authenticated evidence sealed; bytes='+str(result['cipher_bytes']))


if __name__=='__main__':main()
