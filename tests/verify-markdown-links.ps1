#!/usr/bin/env pwsh
#Requires -Version 7

Set-StrictMode -Version Latest
$ErrorActionPreference = "Stop"

$repoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$anchorCache = @{}
$linkCount = 0
$issues = [System.Collections.Generic.List[string]]::new()

function Main {
    Test-MarkdownLinks-TargetFileAndAnchorResolve
}

function Test-MarkdownLinks-TargetFileAndAnchorResolve {
    $markdownFiles = @(
        Get-ChildItem -LiteralPath $repoRoot -Recurse -File -Filter "*.md" |
        Where-Object { $_.FullName -notmatch '[\\/]\.git[\\/]' } |
        Sort-Object FullName
    )

    foreach ($markdownFile in $markdownFiles) {
        $lines = @(Get-MarkdownLines -Path $markdownFile.FullName)
        $referenceDefinitions = @{}

        foreach ($line in $lines) {
            $maskedLine = Hide-InlineCode -Line $line.Text

            if ($maskedLine -match '^\s{0,3}\[(?<label>[^\]]+)\]:\s*(?<target><[^>]+>|\S+)') {
                $label = ([regex]::Replace($Matches['label'].Trim().ToLowerInvariant(), '\s+', ' '))
                $target = $Matches['target']
                $referenceDefinitions[$label] = $target
                Test-MarkdownLink -SourcePath $markdownFile.FullName -LineNumber $line.Number -RawTarget $target
            }
        }

        foreach ($line in $lines) {
            $maskedLine = Hide-InlineCode -Line $line.Text

            foreach ($match in [regex]::Matches($maskedLine, '!?\[(?:[^\[\]]|\[[^\]]*\])*\]\((?<target>[^)]+)\)')) {
                Test-MarkdownLink -SourcePath $markdownFile.FullName -LineNumber $line.Number -RawTarget $match.Groups['target'].Value
            }

            foreach ($match in [regex]::Matches($maskedLine, '!?\[(?<text>(?:[^\[\]]|\[[^\]]*\])*)\]\[(?<label>[^\]]*)\]')) {
                $label = $match.Groups['label'].Value
                if ([string]::IsNullOrWhiteSpace($label)) {
                    $label = $match.Groups['text'].Value
                }
                $labelKey = ([regex]::Replace($label.Trim().ToLowerInvariant(), '\s+', ' '))
                if (-not $referenceDefinitions.ContainsKey($labelKey)) {
                    Add-LinkIssue -SourcePath $markdownFile.FullName -LineNumber $line.Number -Target $match.Value -Reason "reference link label is not defined"
                }
            }

            foreach ($match in [regex]::Matches($maskedLine, '(?i)\b(?:href|src)\s*=\s*["''](?<target>[^"'']+)["'']')) {
                Test-MarkdownLink -SourcePath $markdownFile.FullName -LineNumber $line.Number -RawTarget $match.Groups['target'].Value
            }
        }
    }

    if ($issues.Count -gt 0) {
        $details = $issues -join "`n"
        throw "Markdown link check failed with $($issues.Count) issue(s):`n$details"
    }

    Write-Host "[ok] markdown links verified: $linkCount internal link(s) across $($markdownFiles.Count) file(s)"
}

function Get-MarkdownLines([string]$Path) {
    $lines = [System.IO.File]::ReadAllLines($Path)
    $result = [System.Collections.Generic.List[object]]::new()
    $fenceCharacter = $null
    $fenceLength = 0

    for ($lineIndex = 0; $lineIndex -lt $lines.Length; $lineIndex++) {
        $line = $lines[$lineIndex]
        $trimmedStart = $line.TrimStart()

        if ($null -ne $fenceCharacter) {
            if ($trimmedStart -match '^(?<fence>`{3,}|~{3,})\s*$') {
                $candidate = $Matches['fence']
                if ($candidate[0] -eq $fenceCharacter -and $candidate.Length -ge $fenceLength) {
                    $fenceCharacter = $null
                    $fenceLength = 0
                }
            }
            continue
        }

        if ($trimmedStart -match '^(?<fence>`{3,}|~{3,})') {
            $candidate = $Matches['fence']
            $fenceCharacter = $candidate[0]
            $fenceLength = $candidate.Length
            continue
        }

        $result.Add([pscustomobject]@{
                Number = $lineIndex + 1
                Text   = $line
            })
    }

    return $result.ToArray()
}

function Hide-InlineCode([string]$Line) {
    if (-not $Line.Contains('`')) {
        return $Line
    }

    $characters = $Line.ToCharArray()
    $index = 0
    while ($index -lt $characters.Length) {
        if ($characters[$index] -ne '`') {
            $index++
            continue
        }

        $openingStart = $index
        while ($index -lt $characters.Length -and $characters[$index] -eq '`') {
            $index++
        }
        $runLength = $index - $openingStart
        $searchIndex = $index
        $closingEnd = -1

        while ($searchIndex -lt $characters.Length) {
            if ($characters[$searchIndex] -ne '`') {
                $searchIndex++
                continue
            }

            $closingStart = $searchIndex
            while ($searchIndex -lt $characters.Length -and $characters[$searchIndex] -eq '`') {
                $searchIndex++
            }
            if (($searchIndex - $closingStart) -eq $runLength) {
                $closingEnd = $searchIndex
                break
            }
        }

        if ($closingEnd -gt 0) {
            for ($maskIndex = $openingStart; $maskIndex -lt $closingEnd; $maskIndex++) {
                $characters[$maskIndex] = ' '
            }
            $index = $closingEnd
        }
    }

    return (-join $characters)
}

function Get-MarkdownAnchors([string]$Path) {
    if ($anchorCache.ContainsKey($Path)) {
        return $anchorCache[$Path]
    }

    $anchors = [System.Collections.Generic.HashSet[string]]::new([System.StringComparer]::Ordinal)
    foreach ($line in @(Get-MarkdownLines -Path $Path)) {
        if ($line.Text -match '^\s{0,3}#{1,6}\s+(?<heading>.*?)(?:\s+#+)?\s*$') {
            $heading = $Matches['heading']
            $heading = [regex]::Replace($heading, '!\[([^\]]*)\]\([^)]*\)', '$1')
            $heading = [regex]::Replace($heading, '\[([^\]]*)\]\([^)]*\)', '$1')
            $heading = $heading -replace '<[^>]+>', ''
            $heading = $heading -replace '`', ''
            $heading = $heading.ToLowerInvariant()
            $heading = [regex]::Replace($heading, '[^\p{L}\p{N}\s_-]', '')
            $slug = $heading -replace '\s', '-'

            $candidate = $slug
            $suffix = 1
            while ($anchors.Contains($candidate)) {
                $candidate = "$slug-$suffix"
                $suffix++
            }
            [void]$anchors.Add($candidate)
        }

        foreach ($match in [regex]::Matches($line.Text, '(?i)<a\s+[^>]*(?:id|name)\s*=\s*["''](?<anchor>[^"'']+)["'']')) {
            [void]$anchors.Add($match.Groups['anchor'].Value)
        }
    }

    $anchorCache[$Path] = $anchors
    return $anchors
}

function Add-LinkIssue(
    [string]$SourcePath,
    [int]$LineNumber,
    [string]$Target,
    [string]$Reason
) {
    $relativeSource = [System.IO.Path]::GetRelativePath($repoRoot, $SourcePath)
    $issues.Add("${relativeSource}:${LineNumber}: '$Target' - $Reason")
}

function Test-MarkdownLink(
    [string]$SourcePath,
    [int]$LineNumber,
    [string]$RawTarget
) {
    $target = $RawTarget.Trim()
    if ($target.Length -eq 0) {
        return
    }

    if ($target -match '^<(?<angle>[^>]*)>(?:\s+.*)?$') {
        $target = $Matches['angle']
    }
    elseif ($target -match '^(?<destination>\S+)(?:\s+(?:"[^"]*"|''[^'']*''|\([^)]*\)))?$') {
        $target = $Matches['destination']
    }

    if ($target -match '^[A-Za-z][A-Za-z0-9+.-]*:' -or $target.StartsWith('//')) {
        return
    }
    if ($target.StartsWith('/')) {
        return
    }

    $script:linkCount++

    $pathPart = $target
    $fragment = ''
    $hashIndex = $target.IndexOf('#')
    if ($hashIndex -ge 0) {
        $pathPart = $target.Substring(0, $hashIndex)
        $fragment = $target.Substring($hashIndex + 1)
    }

    $queryIndex = $pathPart.IndexOf('?')
    if ($queryIndex -ge 0) {
        $pathPart = $pathPart.Substring(0, $queryIndex)
    }

    try {
        $pathPart = [System.Uri]::UnescapeDataString($pathPart)
        $fragment = [System.Uri]::UnescapeDataString($fragment)
    }
    catch {
        Add-LinkIssue -SourcePath $SourcePath -LineNumber $LineNumber -Target $RawTarget -Reason "invalid URI encoding"
        return
    }

    $resolvedPath = $SourcePath
    if ($pathPart.Length -gt 0) {
        $sourceDirectory = Split-Path -Parent $SourcePath
        $resolvedPath = [System.IO.Path]::GetFullPath([System.IO.Path]::Combine($sourceDirectory, $pathPart))
    }

    if (-not (Test-Path -LiteralPath $resolvedPath)) {
        Add-LinkIssue -SourcePath $SourcePath -LineNumber $LineNumber -Target $RawTarget -Reason "target does not exist"
        return
    }

    if ($fragment.Length -eq 0) {
        return
    }

    if (Test-Path -LiteralPath $resolvedPath -PathType Leaf) {
        $extension = [System.IO.Path]::GetExtension($resolvedPath)
        if ($extension -ieq '.md') {
            $anchors = Get-MarkdownAnchors -Path $resolvedPath
            if (-not $anchors.Contains($fragment)) {
                Add-LinkIssue -SourcePath $SourcePath -LineNumber $LineNumber -Target $RawTarget -Reason "anchor does not exist"
            }
        }
    }
}

Main

