# OpenSSF

These rules look for changes that weaken how a project protects its source code, its builds and its releases, measured by the criteria of the OpenSSF Scorecard and the Open Source Project Security Baseline. They extend the section "CI and supply chain" of `search.md`.

## How to look

Compare with the state before the change. A finding needs a protection that existed there and that this change removes, narrows or makes ineffective. Name what it covered before and what is no longer covered. If another tool, job or file takes over the same protection, there is no finding, so look for it first, also in reusable workflows and in files of other services.

## What gets weaker

- **OSSF-01** Does the security analysis of the code (SAST) or the search for secrets still run, but cover less: fewer languages or folders, a softer set of rules, no run for pull requests any more, or a result that can no longer fail? [SCORECARD] [OSPS]
- **OSSF-02** Does the security policy lose the private way to report a vulnerability, name a contact that no longer fits the project, or send reporters to public issues? [SCORECARD] [OSPS]
- **OSSF-03** Do the settings of Dependabot or Renovate leave out an ecosystem or folder that they covered before, switch updates off, or ignore security updates of a package without a reason? [SCORECARD]
- **OSSF-04** Does a release lose its signature, provenance or checksums for some of its files, or does a long-lived secret replace a short-lived token for publishing? [SCORECARD] [OSPS]
- **OSSF-05** Is a dependency, action or image that was fixed by a hash now named by a tag, a branch or a range of versions, or does an installation stop checking hashes? An update from one hash to another is fine. [SCORECARD]
- **OSSF-06** Does a fuzzing target or its corpus drop out of the workflow although the code that it tests is still there? [SCORECARD]
- **OSSF-07** Does a file with rules for branches, such as an exported ruleset, or `CODEOWNERS` ask for less than before: fewer required checks or reviews, allowed force pushes, more people who may bypass the rules? [SCORECARD] [OSPS]
- **OSSF-08** Does the license change, or does the license in a manifest no longer match the license file? [OSPS]

## What not to claim

- **OSSF-09** Do not report that a protection is missing if it was missing before the change, and do not recommend a new tool. In the review of a whole repository there is no state before. Then report only a protection that is set up and has no effect, such as a job that can never run. A table made by a program lists what is missing. [OWN]
- **OSSF-10** A program without a language model has already reported new compiled programs, and protections that are gone completely: security policy, license, guide for contributors, update settings, fuzzing, SAST and signatures. Do not repeat this. [OWN]
- **OSSF-11** Settings on GitHub, such as the protection of branches or the default setup of CodeQL, do not stand in the files. Say nothing about them. Never name a score, a level or conformity. [OWN]

## Severity here

Medium if something unsafe could now reach users or the main branch unnoticed, for example because a check no longer runs or a release is no longer signed. Otherwise Low. Higher only if `severity.md` asks for it because of a concrete attack. [OWN]
