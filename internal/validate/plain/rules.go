package plain

// IDs match the public acceptance ledger. Repeated occurrences of one
// indicator contribute only once. Anchors and context are scored separately.
type profile struct {
	id, name         string
	anchors, context []string
}

var profiles = [...]profile{
	{"T001", "cpp", []string{"#include <", "#include \"", "std::", "namespace "}, []string{"int main(", "printf(", ";", "{", "};", "return ", "public:", "<>"}},
	{"T002", "python", []string{"def ", "import ", "if __name__ =="}, []string{"self.", "):", "__init__", "print(", "raise ", "return ", "from "}},
	{"T003", "java", []string{"public class ", "public final class ", "public static void main(", "import java."}, []string{"private ", "package ", "system.out.", "this.", "public ", ";", "{"}},
	{"T004", "go", []string{"package ", "func ", " := "}, []string{"[]", "fmt.", " range ", "func (", " struct {", "return ", "import \""}},
	{"T005", "rust", []string{"\nfn ", " fn ", "use std::", "#[derive(", "impl "}, []string{"let ", "pub ", "&self", "::", "->", "println!", ";", "{"}},
	{"T006", "javascript", []string{"const ", "let ", "function "}, []string{"=>", "console.", ".map(", ".reduce(", "export ", ";", "return "}},
	{"T007", "typescript", []string{"interface ", "export type ", ": number", ": string", ": boolean"}, []string{"export ", "[]", ": ", "{", "=>", ";", "function "}},
	{"T008", "shell", []string{"#!/bin/sh", "#!/bin/bash", "#!/usr/bin/env bash", "; do", "; then"}, []string{"\ndone", "$", "echo ", "printf ", "set -", "for ", "\nfi"}},
	{"T009", "ruby", []string{"require '", "require \"", "module ", "def "}, []string{"\nend", " initialize(", "class ", "@", "puts ", ".new("}},
	{"T010", "php", []string{"<?php", "namespace "}, []string{"$", "function ", "->", "declare(", "echo ", ";", "public ", "foreach ("}},
	{"T011", "perl", []string{"use strict;", "use warnings;", "/perl", "\nmy $", " my $"}, []string{"my @", "print ", "sub ", ";", "@_", "foreach "}},
	{"T012", "makefile", []string{".phony:", "$(cc)", "$(cxx)"}, []string{"$(", ":=", "?=", "+=", "\n\t", "%.o:", "$@", "$^"}},
	{"T013", "cmake", []string{"cmake_minimum_required(", "add_library(", "add_executable(", "target_compile_features(", "target_include_directories("}, []string{"project(", "set(", "cmake_", "version ", ")", "public "}},
	{"T014", "dockerfile", []string{"\nfrom ", "\nworkdir ", "\ncopy ", "\nentrypoint "}, []string{"\nlabel ", "\nenv ", "\nvolume ", "\ncmd ", " as ", "/", "["}},
	{"T015", "sql", []string{"select ", "create table ", "insert into ", "update "}, []string{"from ", " where ", "\nwhere ", "group by ", "order by ", "values (", "primary key", " as ", ";"}},
	{"T016", "html", []string{"<!doctype html", "<html", "</html>", "<body"}, []string{"</head>", "<title>", "<h1", "</p>", "</body>", "<div"}},
	{"T017", "css", []string{"font-family:", "background-color:", "@media ", "font-size:", "display:", "color:"}, []string{"{", "}", ";", "padding:", "border:", "margin:", "line-height:"}},
	{"T018", "markdown", []string{"\n# ", "\n## ", "\n### ", "\n- "}, []string{"](", "**", "\n> ", "\n1. ", "\n- ", "\n\n"}},
	{"T019", "json", []string{}, []string{}},
	{"T020", "yaml", []string{"\n---\n", ":\n  ", "\n  - "}, []string{": ", "true", "false", "\n    ", "\n  "}},
	{"T021", "xml", []string{"<?xml ", "xmlns=", "<?xml\n"}, []string{"</", ">", "version=", "\"", "/>", "encoding="}},
	{"T022", "toml", []string{}, []string{}},
	{"T023", "ini", []string{}, []string{}},
	{"T024", "dotenv", []string{}, []string{}},
	{"T025", "csv", []string{}, []string{}},
	{"T026", "lua", []string{"local ", "ipairs(", "pairs(", "\nend\n"}, []string{" in ", " do\n", "print(", "function ", " = ", "{"}},
	{"T027", "kotlin", []string{"fun ", "data class ", "val "}, []string{"val ", "println(", "int", ": ", "main()", "class "}},
	{"T028", "swift", []string{"import foundation", "func ", "struct "}, []string{"let ", "var ", "-> ", "\\(", "string", ": ", "return "}},
	{"T029", "scala", []string{"object ", "case class ", "extends app", "seq[", "list["}, []string{"def ", "val ", ": ", " = ", "println(", ".map(", "{"}},
	{"T030", "haskell", []string{"\nmodule ", " where\n", " :: "}, []string{" -> ", "main = do", "data ", "import ", " = ", "print (", "io ()"}},
	{"T031", "r", []string{" <- ", "library(", "data.frame("}, []string{"c(", "function(", "mean(", "print(", "summary(", "sd(", "lm("}},
	{"T032", "tex", []string{"\\documentclass", "\\begin{", "\\end{"}, []string{"\\usepackage", "\\section{", "\\chapter{", "\\textbf{", "{document}", "}"}},
	{"T033", "graphql", []string{"type query ", "query ", "mutation ", "type ", "fragment "}, []string{"id: id", "!:", "string!", "[", "int!", "{", "\n}", "$", "!", "first: "}},
}
